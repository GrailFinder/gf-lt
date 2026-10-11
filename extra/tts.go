//go:build extra
// +build extra

package extra

import (
	"gf-lt/config"
	"gf-lt/models"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"

	google_translate_tts "github.com/GrailFinder/google-translate-tts"
)

var (
	TTSTextChan  = make(chan string, 10000)
	TTSFlushChan = make(chan bool, 1)
	TTSDoneChan  = make(chan bool, 1)
	// TTSBusy is true from the moment an orator starts consuming a response's
	// text until it has played the flushed batch (or been interrupted/stopped).
	// Live conversation mode reads it to barge in on TTS that outlives the LLM
	// round. The orator readroutine owns it, so make it atomic.
	TTSBusy atomic.Bool
	// endsWithPunctuation = regexp.MustCompile(`[;.!?]$`)
)

type Orator interface {
	Speak(text string) error
	Stop()
	// Configure swaps the per-model synthesis settings at runtime, e.g. when the
	// user picks another entry from the TTS presets in the props table. format
	// is a response_format name ("wav", "mp3", ...); empty means "wav".
	Configure(model, voice, voiceRef, refText string, speed float32, format string)
	// pause and resume?
	GetLogger() *slog.Logger
}

// resolveFormat picks the response_format to request. audio.cpp only encodes
// WAV, so that is the default rather than the historical mp3; an explicit
// TTS_FORMAT still wins for other OpenAI-compatible servers.
func resolveFormat(cfg *config.Config) models.AudioFormat {
	return resolveFormatString(cfg.TTS_FORMAT)
}

// resolveFormatString is resolveFormat for an already-extracted value, used by
// the runtime preset switch as well as at construction time.
func resolveFormatString(f string) models.AudioFormat {
	if f = strings.ToLower(strings.TrimSpace(f)); f != "" {
		return models.AudioFormat(f)
	}
	return models.AFWav
}

func NewOrator(log *slog.Logger, cfg *config.Config) Orator {
	provider := cfg.TTS_PROVIDER
	if provider == "" {
		provider = "google" // does not require local setup
	}
	switch strings.ToLower(provider) {
	case "openai", "kokoro", "audiocpp": // OpenAI-compatible TTS
		voice := cfg.TTSVoice()
		orator := &OpenAICompatOrator{
			logger:   log,
			URL:      cfg.TTS_URL,
			Format:   resolveFormatString(voice.Format),
			Speed:    voice.Speed,
			Voice:    voice.Voice,
			Model:    voice.Model,
			VoiceRef: voice.VoiceRef,
			RefText:  voice.ReferenceText,
		}
		if orator.Model == "" {
			orator.Model = "tts-1"
		}
		// audio.cpp names its models explicitly (e.g. "omnivoice"); the OpenAI
		// default would 404 on unknown model id.
		if orator.VoiceRef != "" && orator.RefText == "" {
			log.Warn("TTS_VOICE_REF is set without TTS_REFERENCE_TEXT; OmniVoice rejects clones with no reference transcript")
		}
		orator.tryQuantize()
		go orator.readroutine()
		go orator.stoproutine()
		return orator
	default:
		language := cfg.TTS_LANGUAGE
		if language == "" {
			language = "en"
		}
		speech := &google_translate_tts.Speech{
			Folder:   os.TempDir() + "/gf-lt-tts", // Temporary directory for caching
			Language: language,
			Proxy:    "", // Proxy not supported
			Speed:    cfg.TTS_SPEED,
		}
		orator := &GoogleTranslateOrator{
			logger: log,
			speech: speech,
			Speed:  cfg.TTS_SPEED,
		}
		go orator.readroutine()
		go orator.stoproutine()
		return orator
	}
}
