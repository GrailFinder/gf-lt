//go:build extra
// +build extra

package extra

import (
	"bytes"
	"encoding/json"
	"fmt"
	"gf-lt/models"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/neurosnap/sentences/english"
)

type OpenAICompatOrator struct {
	logger *slog.Logger
	mu     sync.Mutex
	URL    string
	Format models.AudioFormat
	Speed  float32
	Voice  string
	Model  string
	// audio.cpp voice cloning. VoiceRef is a server-side path (never uploaded),
	// and RefText is the transcript of that audio -- OmniVoice rejects a clone
	// with no reference_text. When VoiceRef is set, voice/preset lookup is
	// skipped so a stale TTS_VOICE cannot shadow the clone reference.
	VoiceRef string
	RefText  string
	// fields for playback control
	cmd    *exec.Cmd
	cmdMu  sync.Mutex
	stopCh chan struct{}
	// textBuffer, interrupt etc. remain the same
	textBuffer strings.Builder
	interrupt  bool
	// dropSpeed is set once a model has rejected the optional "speed" control
	// (see requestSound), so later requests skip it instead of failing each time.
	dropSpeed atomic.Bool
}

func (o *OpenAICompatOrator) GetLogger() *slog.Logger {
	return o.logger
}

// oratorParams is a point-in-time copy of the mutable per-model fields, so a
// concurrent Configure (props-table model switch) cannot tear a request.
type oratorParams struct {
	Format   models.AudioFormat
	Speed    float32
	Voice    string
	Model    string
	VoiceRef string
	RefText  string
}

func (o *OpenAICompatOrator) params() oratorParams {
	o.mu.Lock()
	defer o.mu.Unlock()
	return oratorParams{
		Format:   o.Format,
		Speed:    o.Speed,
		Voice:    o.Voice,
		Model:    o.Model,
		VoiceRef: o.VoiceRef,
		RefText:  o.RefText,
	}
}

// Configure swaps the model/voice settings at runtime. Used when the user picks
// another TTS preset. Resets the learned "this model rejects speed" flag.
func (o *OpenAICompatOrator) Configure(model, voice, voiceRef, refText string, speed float32, format string) {
	o.mu.Lock()
	o.Model = model
	o.Voice = voice
	o.VoiceRef = voiceRef
	o.RefText = refText
	o.Speed = speed
	o.Format = resolveFormatString(format)
	o.mu.Unlock()
	o.dropSpeed.Store(false)
	o.logger.Info("tts reconfigured", "model", model, "voice", voice, "clone", voiceRef != "")
}

func (o *OpenAICompatOrator) fetchAudio(text string) ([]byte, error) {
	body, err := o.requestSound(text)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("failed to read audio: %w", err)
	}
	return data, nil
}

func (o *OpenAICompatOrator) playAudio(data []byte) error {
	var stderrBuf bytes.Buffer
	cmd := exec.Command("ffplay", "-nodisp", "-autoexit", "-i", "pipe:0")
	cmd.Stderr = &stderrBuf
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("failed to get stdin pipe: %w", err)
	}
	o.cmdMu.Lock()
	o.cmd = cmd
	o.stopCh = make(chan struct{})
	o.cmdMu.Unlock()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start ffplay: %w", err)
	}
	copyErr := make(chan error, 1)
	go func() {
		_, err := io.Copy(stdin, bytes.NewReader(data))
		stdin.Close()
		copyErr <- err
	}()
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	select {
	case <-o.stopCh:
		if o.cmd != nil && o.cmd.Process != nil {
			o.cmd.Process.Kill()
		}
		<-done
		return nil
	case copyErrVal := <-copyErr:
		if copyErrVal != nil {
			if !strings.Contains(copyErrVal.Error(), "broken pipe") {
				o.logger.Error("stdin copy failed", "stderr", stderrBuf.String(), "error", copyErrVal)
				if o.cmd != nil && o.cmd.Process != nil {
					o.cmd.Process.Kill()
				}
				<-done
				return copyErrVal
			}
		}
		return <-done
	case err := <-done:
		if err != nil {
			o.logger.Error("ffplay exited with error", "stderr", stderrBuf.String(), "exit", err)
		}
		return err
	}
}

func (o *OpenAICompatOrator) Speak(text string) error {
	o.logger.Debug("fn: Speak is called", "text-len", len(text))
	data, err := o.fetchAudio(text)
	if err != nil {
		return err
	}
	return o.playAudio(data)
}

type audioResult struct {
	data []byte
	err  error
}

func (o *OpenAICompatOrator) speakSentences(sentences []string) {
	if len(sentences) == 0 {
		return
	}
	data, err := o.fetchAudio(sentences[0])
	if err != nil {
		o.logger.Error("fetch failed", "sentence", sentences[0], "error", err)
		return
	}
	for i := 0; i < len(sentences); i++ {
		o.mu.Lock()
		interrupted := o.interrupt
		o.mu.Unlock()
		if interrupted {
			return
		}
		var nextCh chan audioResult
		if i+1 < len(sentences) {
			nextCh = make(chan audioResult, 1)
			idx := i + 1
			go func() {
				d, err := o.fetchAudio(sentences[idx])
				nextCh <- audioResult{d, err}
			}()
		}
		o.logger.Debug("playing sentence", "sentence", sentences[i])
		if err := o.playAudio(data); err != nil {
			o.logger.Error("playback failed", "sentence", sentences[i], "error", err)
			return
		}
		if nextCh != nil {
			result := <-nextCh
			if result.err != nil {
				o.logger.Error("fetch failed", "sentence", sentences[i+1], "error", result.err)
				return
			}
			data = result.data
		}
	}
}
func (o *OpenAICompatOrator) tryQuantize() {
	modelURL := strings.Replace(o.URL, "/v1/audio/speech", "/v1/model", 1)
	if modelURL == o.URL {
		return
	}
	payload, err := json.Marshal(map[string]interface{}{
		"language": "english",
		"quantize": true,
	})
	if err != nil {
		o.logger.Warn("tts quantize: marshal failed", "error", err)
		return
	}
	resp, err := http.DefaultClient.Post(modelURL, "application/json", bytes.NewReader(payload)) //nolint:noctx
	if err != nil {
		o.logger.Warn("tts quantize: request failed", "url", modelURL, "error", err)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	o.logger.Info("tts quantize", "status", resp.StatusCode, "response", strings.TrimSpace(string(body)))
}

// ttsNoRuntimeSpeed reports whether a model is known to reject optional runtime
// style controls. audio.cpp's PocketTTS backend answers HTTP 500 with
// "does not support runtime style controls" when "speed" is present.
func ttsNoRuntimeSpeed(model string) bool {
	m := strings.ToLower(model)
	return strings.Contains(m, "pocket-tts") || strings.Contains(m, "pocket_tts") ||
		strings.Contains(m, "pockettts")
}

// isUnsupportedRuntimeControl matches the server's rejection of an optional
// control (like "speed") so requestSound can retry without it.
func isUnsupportedRuntimeControl(body []byte) bool {
	s := strings.ToLower(string(body))
	return strings.Contains(s, "runtime style controls") ||
		(strings.Contains(s, "unsupported") && strings.Contains(s, "speed"))
}

// buildSoundPayload builds the /v1/audio/speech body. withSpeed is false when
// the model is known to reject runtime speed or has already rejected it.
func (o *OpenAICompatOrator) buildSoundPayload(p oratorParams, text string, withSpeed bool) map[string]interface{} {
	payload := map[string]interface{}{
		"model":           p.Model,
		"input":           text,
		"response_format": string(p.Format),
	}
	if p.VoiceRef != "" {
		// Cloning path: audio.cpp reads the file server-side. Sending "voice" too
		// would make the server prefer a preset and ignore the reference audio.
		payload["voice_ref"] = p.VoiceRef
		if p.RefText != "" {
			payload["reference_text"] = p.RefText
		}
	} else {
		payload["voice"] = p.Voice
	}
	// Only send speed when configured. audio.cpp rejects a non-positive or
	// unsupported speed, so an unset value must stay out of the body.
	if withSpeed && p.Speed > 0 {
		payload["speed"] = p.Speed
	}
	return payload
}

func (o *OpenAICompatOrator) postSound(payload map[string]interface{}) (*http.Response, error) {
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal payload: %w", err)
	}
	req, err := http.NewRequest("POST", o.URL, bytes.NewBuffer(payloadBytes)) //nolint:noctx
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	return resp, nil
}

func (o *OpenAICompatOrator) requestSound(text string) (io.ReadCloser, error) {
	if o.URL == "" {
		return nil, fmt.Errorf("TTS URL is empty")
	}
	p := o.params()
	withSpeed := p.Speed > 0 && !o.dropSpeed.Load() && !ttsNoRuntimeSpeed(p.Model)
	resp, err := o.postSound(o.buildSoundPayload(p, text, withSpeed))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	// The model may reject an optional control we sent (e.g. PocketTTS and
	// "speed"). Drop it, remember the model, and retry once so a per-model
	// limitation does not fail every sentence.
	if withSpeed && isUnsupportedRuntimeControl(body) {
		o.dropSpeed.Store(true)
		o.logger.Warn("tts model rejects runtime speed; retrying without it",
			"model", p.Model, "response", strings.TrimSpace(string(body)))
		retry, retryErr := o.postSound(o.buildSoundPayload(p, text, false))
		if retryErr != nil {
			return nil, retryErr
		}
		if retry.StatusCode == http.StatusOK {
			return retry.Body, nil
		}
		retryBody, _ := io.ReadAll(retry.Body)
		retry.Body.Close()
		return nil, fmt.Errorf("status %d: %s", retry.StatusCode, strings.TrimSpace(string(retryBody)))
	}
	return nil, fmt.Errorf("status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}

func (o *OpenAICompatOrator) stoproutine() {
	for {
		<-TTSDoneChan
		o.logger.Debug("orator got done signal")
		// 1. Stop any ongoing playback (kills external player, closes stopCh)
		o.Stop()
		// 2. Drain any pending text chunks
		for len(TTSTextChan) > 0 {
			<-TTSTextChan
		}
		// 3. Reset internal state
		o.mu.Lock()
		o.textBuffer.Reset()
		o.interrupt = true
		o.mu.Unlock()
		TTSBusy.Store(false)
	}
}

func (o *OpenAICompatOrator) Stop() {
	o.cmdMu.Lock()
	defer o.cmdMu.Unlock()
	// Signal any running Speak to stop
	if o.stopCh != nil {
		select {
		case <-o.stopCh: // already closed
		default:
			close(o.stopCh)
		}
		o.stopCh = nil
	}
	// Kill the external player process if it's still running
	if o.cmd != nil && o.cmd.Process != nil {
		o.cmd.Process.Kill()
		o.cmd.Wait() // clean up zombie process
		o.cmd = nil
	}
	// Also reset text buffer and interrupt flag (with o.mu)
	o.mu.Lock()
	o.textBuffer.Reset()
	o.interrupt = true
	o.mu.Unlock()
}

func (o *OpenAICompatOrator) readroutine() {
	tokenizer, _ := english.NewSentenceTokenizer(nil)
	for {
		select {
		case chunk := <-TTSTextChan:
			TTSBusy.Store(true)
			o.mu.Lock()
			o.interrupt = false
			_, err := o.textBuffer.WriteString(chunk)
			if err != nil {
				o.logger.Warn("failed to write to stringbuilder", "error", err)
				o.mu.Unlock()
				continue
			}
			text := o.textBuffer.String()
			sentences := tokenizer.Tokenize(text)
			o.logger.Debug("adding chunk", "chunk", chunk, "text", text, "sen-len", len(sentences))
			if len(sentences) <= 1 {
				o.mu.Unlock()
				continue
			}
			completeSentences := sentences[:len(sentences)-1]
			remaining := sentences[len(sentences)-1].Text
			o.textBuffer.Reset()
			o.textBuffer.WriteString(remaining)
			o.mu.Unlock()
			var texts []string
			for _, sentence := range completeSentences {
				cleanedText := models.CleanText(sentence.Text)
				if cleanedText != "" {
					texts = append(texts, cleanedText)
				}
			}
			if len(texts) > 0 {
				o.mu.Lock()
				interrupted := o.interrupt
				o.mu.Unlock()
				if !interrupted {
					o.speakSentences(texts)
				}
			}
		case <-TTSFlushChan:
			o.logger.Debug("got flushchan signal start")
			if len(TTSTextChan) > 0 {
				for chunk := range TTSTextChan {
					o.mu.Lock()
					_, err := o.textBuffer.WriteString(chunk)
					o.mu.Unlock()
					if err != nil {
						o.logger.Warn("failed to write to stringbuilder", "error", err)
						continue
					}
					if len(TTSTextChan) == 0 {
						break
					}
				}
			}
			o.mu.Lock()
			remaining := o.textBuffer.String()
			remaining = models.CleanText(remaining)
			o.textBuffer.Reset()
			o.mu.Unlock()
			if remaining == "" {
				TTSBusy.Store(false)
				continue
			}
			o.logger.Debug("calling speakSentences with remainder", "rem", remaining)
			var texts []string
			for _, rs := range tokenizer.Tokenize(remaining) {
				o.mu.Lock()
				interrupt := o.interrupt
				o.mu.Unlock()
				if interrupt {
					break
				}
				texts = append(texts, rs.Text)
			}
			if len(texts) > 0 {
				o.speakSentences(texts)
			}
			// The flushed batch has been played (or cut short by Stop).
			TTSBusy.Store(false)
		}
	}
}
