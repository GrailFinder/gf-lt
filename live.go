package main

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"gf-lt/models"
	"gf-lt/tools"
)

// Live conversation mode.
//
// Unlike dictation (ctrl+r), which drops finalized speech into the input and
// waits for escape, live mode sends each finalized utterance straight to the
// LLM and speaks the reply. Speech that lands while the bot is still
// thinking/speaking barges in: the LLM stream and TTS playback are cut and the
// new utterance starts the next turn.
//
// Tool use is switched off for the duration of live mode, because a tool round
// can run for minutes and turn-taking is meaningless across it. The previous
// tool setting is restored when live mode is left.
//
// The mic hears whatever the speakers play; use headphones, or the bot's own
// TTS will barge itself in.
var (
	liveMode      atomic.Bool
	livePrevTools bool

	liveCancelMu sync.Mutex
	liveCancel   chan struct{}

	// guarded by liveMu
	liveLastFinal string
	liveMu        sync.Mutex
)

// Ported from gowhisp's processor: refuse noise-level finals so a cough does
// not become a turn.
var liveFillerWords = map[string]bool{
	"yeah": true, "hmm": true, "mm-hmm": true, "uh-huh": true,
	"okay": true, "right": true, "um": true, "uh": true, "ah": true,
	"oh": true, "hm": true, "nah": true, "mhm": true, "mmm": true,
	"heh": true, "ha": true, "yep": true, "nope": true,
	"mm": true, "ahh": true, "ok": true, "k": true, "ye": true,
	"mh": true, "huh": true,
}

var liveShortWhitelist = map[string]bool{
	"no": true, "hi": true, "ok": true, "ja": true,
	"oh": true, "ah": true, "hm": true, "ha": true,
	"mm": true, "eh": true, "mh": true,
}

// toggleLiveMode flips live conversation mode on or off.
func toggleLiveMode() {
	if liveMode.Load() {
		stopLiveMode()
		return
	}
	startLiveMode()
}

func startLiveMode() {
	if !cfg.STT_ENABLED {
		showToast("live mode", "STT is not enabled")
		return
	}
	if asr == nil {
		showToast("live mode", "STT backend unavailable")
		return
	}
	if liveMode.Load() {
		return
	}
	// Drop any dictation session so we own the utterance channels.
	if asr.IsRecording() {
		if _, err := asr.StopRecording(); err != nil {
			logger.Error("live: failed to stop dictation", "error", err)
		}
	}
	if err := asr.StartRecording(); err != nil {
		logger.Error("live: failed to start recording", "error", err)
		showToast("live mode", "failed to start recording: "+err.Error())
		return
	}
	utters := asr.Utterances()
	errs := asr.Errors()
	if utters == nil && errs == nil {
		showToast("live mode", "STT backend does not support live mode")
		return
	}

	livePrevTools = cfg.ToolUse
	cfg.ToolUse = false
	UpdateToolCapabilities()

	liveCancelMu.Lock()
	liveCancel = make(chan struct{})
	cancelCh := liveCancel
	liveCancelMu.Unlock()

	liveMu.Lock()
	liveLastFinal = ""
	liveMu.Unlock()

	liveMode.Store(true)
	go liveLoop(utters, errs, cancelCh)
	updateStatusLine()
	logger.Info("live mode enabled")
	showToast("live mode", "ON — speak; F11 to stop (tools disabled)")
}

func stopLiveMode() {
	if !liveMode.Load() {
		return
	}
	liveMode.Store(false)

	liveCancelMu.Lock()
	if liveCancel != nil {
		close(liveCancel)
		liveCancel = nil
	}
	liveCancelMu.Unlock()

	if asr != nil && asr.IsRecording() {
		if _, err := asr.StopRecording(); err != nil {
			logger.Error("live: failed to stop recording", "error", err)
		}
	}
	// Restore whatever tool setting was active before live mode took over.
	cfg.ToolUse = livePrevTools
	UpdateToolCapabilities()
	updateStatusLine()
	logger.Info("live mode disabled")
	showToast("live mode", "OFF")
}

func liveLoop(utters <-chan string, errs <-chan error, cancelCh chan struct{}) {
	for utters != nil || errs != nil {
		select {
		case <-cancelCh:
			return
		case text, ok := <-utters:
			if !ok {
				utters = nil
				continue
			}
			handleLiveTranscript(text)
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			logger.Error("live: stt error", "error", err)
			showToast("stt error", err.Error())
		}
	}
}

// validLiveTranscript filters transcripts that should not start a turn.
func validLiveTranscript(text string) bool {
	if len(text) < 2 {
		return false
	}
	cleaned := strings.TrimRight(strings.ToLower(strings.TrimSpace(text)), "?.!,;:")
	if liveFillerWords[cleaned] {
		return false
	}
	if len(cleaned) < 3 && !liveShortWhitelist[cleaned] {
		return false
	}
	if strings.HasPrefix(text, "#") {
		return false
	}
	liveMu.Lock()
	dup := text == liveLastFinal
	liveMu.Unlock()
	if dup {
		return false
	}
	return true
}

func handleLiveTranscript(text string) {
	text = strings.TrimSpace(text)
	if !validLiveTranscript(text) {
		logger.Debug("live: filtered transcript", "text", text)
		return
	}

	// TTS can outlive the LLM round: chatRound clears botRespMode as soon as the
	// stream ends, then the orator keeps playing the flushed sentences. Include
	// TTSIsBusy() or speech during that tail would talk over the old reply.
	llmBusy := botRespMode.Load() || toolRunningMode.Load()
	ttsBusy := TTSIsBusy()
	if llmBusy || ttsBusy {
		// Barge in: abort the running LLM stream and cut TTS playback. The
		// chatRound for this new message resets interruptResp when it starts.
		interruptResp.Store(true)
		cancelInFlightRequest()
		// A tool parked on a confirmation prompt is not streaming; withdraw the
		// prompt so barge-in actually takes effect.
		tools.CancelPendingConfirmation()
		botRespMode.Store(false)
		signalTTSDone()
		logger.Info("live: barge-in", "text", text, "llm_busy", llmBusy, "tts_busy", ttsBusy)
	}

	liveMu.Lock()
	liveLastFinal = text
	liveMu.Unlock()

	sendLiveMessage(text)
}

// sendLiveMessage mirrors the escape-to-send path in the tui key handler.
func sendLiveMessage(text string) {
	persona := cfg.UserRole
	if cfg.WriteNextMsgAs != "" {
		persona = cfg.WriteNextMsgAs
	}
	msgText := text
	if !injectRole {
		if matches := models.RoleRE.FindStringSubmatch(msgText); len(matches) > 1 {
			persona = matches[1]
			msgText = strings.TrimLeft(msgText[len(matches[0]):], " ")
		}
	}
	msgText = strings.TrimSpace(msgText)
	if msgText == "" {
		return
	}

	if app != nil {
		app.QueueUpdateDraw(func() {
			nl := "\n\n"
			prevText := textView.GetText(true)
			if strings.HasSuffix(prevText, nl) {
				nl = ""
			} else if strings.HasSuffix(prevText, "\n") {
				nl = "\n"
			}
			fmt.Fprintf(textView, "%s[-:-:b](%d) <%s>: [-:-:-]\n%s\n",
				nl, len(chatBody.Messages), persona, msgText)
			textArea.SetText("", true)
			if cfg.AutoScrollEnabled {
				textView.ScrollToEnd()
			}
			colorText()
		})
	}

	req := &models.ChatRoundReq{Role: persona, UserMsg: msgText}
	liveCancelMu.Lock()
	cancelCh := liveCancel
	liveCancelMu.Unlock()
	if cancelCh == nil {
		// live mode was turned off between the transcript arriving and here
		return
	}
	select {
	case chatRoundChan <- req:
	case <-cancelCh:
	}
}
