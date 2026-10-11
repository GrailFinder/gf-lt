//go:build extra
// +build extra

package extra

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"gf-lt/config"

	"github.com/BurntSushi/toml"
)

// captureSpeech stands up a stub that records the JSON body gf-lt sends to
// /v1/audio/speech and replies with a minimal 200.
func captureSpeech(t *testing.T) (*httptest.Server, *map[string]interface{}) {
	t.Helper()
	got := map[string]interface{}{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		// Reset first: unmarshalling into a reused map merges keys, so a field
		// present on an earlier request would leak into the next assertion.
		for k := range got {
			delete(got, k)
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("unmarshal body %q: %v", body, err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func oratorForURL(url string, mutate func(*config.Config)) *OpenAICompatOrator {
	cfg := &config.Config{
		TTS_URL:   url,
		TTS_MODEL: "omnivoice",
		// Zero so tests start from "unset" and opt in explicitly.
		TTS_SPEED: 0,
	}
	if mutate != nil {
		mutate(cfg)
	}
	return &OpenAICompatOrator{
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		URL:      url,
		Format:   resolveFormat(cfg),
		Speed:    cfg.TTS_SPEED,
		Voice:    cfg.TTS_VOICE,
		Model:    cfg.TTS_MODEL,
		VoiceRef: cfg.TTS_VOICE_REF,
		RefText:  cfg.TTS_REFERENCE_TEXT,
	}
}

// audio.cpp only encodes WAV, so the default must never be mp3.
func TestSpeechDefaultsToWav(t *testing.T) {
	srv, got := captureSpeech(t)
	o := oratorForURL(srv.URL, nil)
	if o.Format != "wav" {
		t.Fatalf("default format = %q, want wav", o.Format)
	}
	if _, err := o.requestSound("Hi."); err != nil {
		t.Fatal(err)
	}
	if rf := (*got)["response_format"]; rf != "wav" {
		t.Errorf("response_format = %v, want wav", rf)
	}
}

// An unset speed must be omitted: audio.cpp rejects an unsupported speed.
func TestSpeechOmitsUnsetSpeed(t *testing.T) {
	srv, got := captureSpeech(t)
	o := oratorForURL(srv.URL, func(c *config.Config) { c.TTS_SPEED = 0 })
	if _, err := o.requestSound("Hi."); err != nil {
		t.Fatal(err)
	}
	if _, ok := (*got)["speed"]; ok {
		t.Errorf("speed should be omitted when unset, got %v", (*got)["speed"])
	}
}

func TestSpeechIncludesPositiveSpeed(t *testing.T) {
	srv, got := captureSpeech(t)
	o := oratorForURL(srv.URL, func(c *config.Config) { c.TTS_SPEED = 1.1 })
	if _, err := o.requestSound("Hi."); err != nil {
		t.Fatal(err)
	}
	if sp := (*got)["speed"]; sp != 1.1 {
		t.Errorf("speed = %v, want 1.1", sp)
	}
}

// PocketTTS rejects runtime style controls, so speed must never be sent for it
// even when TTS_SPEED is configured.
func TestSpeechOmitsSpeedForPocketTTS(t *testing.T) {
	srv, got := captureSpeech(t)
	o := oratorForURL(srv.URL, func(c *config.Config) {
		c.TTS_MODEL = "pocket-tts"
		c.TTS_SPEED = 1.1
	})
	if _, err := o.requestSound("Hi."); err != nil {
		t.Fatal(err)
	}
	if sp, ok := (*got)["speed"]; ok {
		t.Errorf("pocket-tts must not be sent speed, got %v", sp)
	}
}

// Configure swaps the live model/voice settings, as the props-table picker does,
// including dropping speed for a model that rejects it.
func TestConfigureSwitchesModelVoiceAndSpeed(t *testing.T) {
	srv, got := captureSpeech(t)
	o := oratorForURL(srv.URL, func(c *config.Config) { c.TTS_SPEED = 1.1 })

	if _, err := o.requestSound("Hi."); err != nil {
		t.Fatal(err)
	}
	if (*got)["model"] != "omnivoice" {
		t.Fatalf("initial model = %v, want omnivoice", (*got)["model"])
	}
	if _, ok := (*got)["speed"]; !ok {
		t.Fatalf("omnivoice should receive speed")
	}

	o.Configure("pocket-tts", "azelma", "", "", 1.2, "wav")
	if _, err := o.requestSound("Hi."); err != nil {
		t.Fatal(err)
	}
	if (*got)["model"] != "pocket-tts" {
		t.Errorf("model after Configure = %v, want pocket-tts", (*got)["model"])
	}
	if (*got)["voice"] != "azelma" {
		t.Errorf("voice after Configure = %v, want azelma", (*got)["voice"])
	}
	if _, ok := (*got)["speed"]; ok {
		t.Errorf("pocket-tts must not receive speed after Configure")
	}
}

// Configuring a clone reference switches the payload to the cloning path.
func TestConfigureSwitchesToClone(t *testing.T) {
	srv, got := captureSpeech(t)
	o := oratorForURL(srv.URL, nil)
	o.Configure("omnivoice", "stale", "/tmp/ref.wav", "transcript", 1.1, "wav")
	if _, err := o.requestSound("Hi."); err != nil {
		t.Fatal(err)
	}
	if (*got)["voice_ref"] != "/tmp/ref.wav" {
		t.Errorf("voice_ref = %v, want /tmp/ref.wav", (*got)["voice_ref"])
	}
	if _, ok := (*got)["voice"]; ok {
		t.Errorf("voice must be omitted on the clone path, got %v", (*got)["voice"])
	}
}

// An unknown model that rejects speed is learned: the request is retried
// without it, and later requests skip it outright.
func TestSpeechRetriesWithoutSpeedOnRuntimeControlError(t *testing.T) {
	var withSpeed, withoutSpeed int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var got map[string]interface{}
		_ = json.Unmarshal(body, &got)
		if _, ok := got["speed"]; ok {
			withSpeed++
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, `{"error":{"message":"SomeTTS framework session does not support runtime style controls"}}`)
			return
		}
		withoutSpeed++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	o := oratorForURL(srv.URL, func(c *config.Config) {
		c.TTS_MODEL = "sometts" // not in the proactive pocket-tts list
		c.TTS_SPEED = 1.1
	})
	if _, err := o.requestSound("Hi."); err != nil {
		t.Fatal(err)
	}
	if _, err := o.requestSound("Hi again."); err != nil {
		t.Fatal(err)
	}
	if withSpeed != 1 {
		t.Errorf("speed sent %d times, want 1 (failed once, then dropped)", withSpeed)
	}
	if withoutSpeed != 2 {
		t.Errorf("no-speed requests = %d, want 2", withoutSpeed)
	}
}

// With a clone reference set, "voice" must be omitted so the server cannot
// prefer a preset and ignore the reference audio.
func TestSpeechCloneSendsVoiceRefNotVoice(t *testing.T) {
	srv, got := captureSpeech(t)
	o := oratorForURL(srv.URL, func(c *config.Config) {
		c.TTS_VOICE_REF = "/tmp/ref.wav"
		c.TTS_REFERENCE_TEXT = "reference transcript"
		c.TTS_VOICE = "alba" // stale preset that must not be sent
	})
	if _, err := o.requestSound("Hi."); err != nil {
		t.Fatal(err)
	}
	if vr := (*got)["voice_ref"]; vr != "/tmp/ref.wav" {
		t.Errorf("voice_ref = %v, want /tmp/ref.wav", vr)
	}
	if rt := (*got)["reference_text"]; rt != "reference transcript" {
		t.Errorf("reference_text = %v, want reference transcript", rt)
	}
	if _, ok := (*got)["voice"]; ok {
		t.Errorf("voice must be omitted on the clone path, got %v", (*got)["voice"])
	}
}

// Without a clone reference, plain preset "voice" is still sent.
func TestSpeechNonCloneSendsVoice(t *testing.T) {
	srv, got := captureSpeech(t)
	o := oratorForURL(srv.URL, func(c *config.Config) { c.TTS_VOICE = "alba" })
	if _, err := o.requestSound("Hi."); err != nil {
		t.Fatal(err)
	}
	if v := (*got)["voice"]; v != "alba" {
		t.Errorf("voice = %v, want alba", v)
	}
	if _, ok := (*got)["voice_ref"]; ok {
		t.Errorf("voice_ref should be absent, got %v", (*got)["voice_ref"])
	}
}

func TestSpeechSurfacesServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `{"error":{"message":"OmniVoice native voice clone currently requires reference_text"}}`)
	}))
	defer srv.Close()
	o := oratorForURL(srv.URL, func(c *config.Config) { c.TTS_VOICE_REF = "/tmp/ref.wav" })
	_, err := o.requestSound("Hi.")
	if err == nil {
		t.Fatal("expected an error from a 500 response")
	}
	if !strings.Contains(err.Error(), "requires reference_text") {
		t.Errorf("error should carry the server message, got: %v", err)
	}
}

// The checked-in config.toml must actually resolve to an audio.cpp setup.
func TestRepoConfigTargetsAudioCpp(t *testing.T) {
	raw, err := os.ReadFile("../config.toml")
	if err != nil {
		t.Skipf("config.toml not readable: %v", err)
	}
	var cfg config.Config
	if _, err := toml.Decode(string(raw), &cfg); err != nil {
		t.Fatalf("config.toml does not parse: %v", err)
	}
	// Resolve through the presets so this works whether config.toml uses
	// [[TTS_PRESETS]] or the flat TTS_* keys.
	v := cfg.TTSVoice()
	if v.Format != "wav" {
		t.Errorf("effective TTS format = %q, want wav", v.Format)
	}
	if v.VoiceRef == "" {
		t.Skip("config.toml sets no clone reference; nothing to assert")
	}
	if v.ReferenceText == "" {
		t.Error("VoiceRef is set but ReferenceText is empty; OmniVoice returns HTTP 500")
	}
}
