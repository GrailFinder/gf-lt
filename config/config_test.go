package config

import "testing"

func TestTTSVoiceFallsBackToFlatKeysWithoutPresets(t *testing.T) {
	c := &Config{
		TTS_MODEL:          "omnivoice",
		TTS_VOICE:          "nessi_sample",
		TTS_VOICE_REF:      "/tmp/ref.wav",
		TTS_REFERENCE_TEXT: "transcript",
		TTS_SPEED:          1.1,
		TTS_FORMAT:         "wav",
	}
	got := c.TTSVoice()
	want := TTSVoiceSettings{
		Model: "omnivoice", Voice: "nessi_sample", VoiceRef: "/tmp/ref.wav",
		ReferenceText: "transcript", Speed: 1.1, Format: "wav",
	}
	if got != want {
		t.Errorf("TTSVoice() = %+v, want %+v", got, want)
	}
	if c.ActiveTTSPreset() != nil {
		t.Errorf("ActiveTTSPreset() should be nil without presets")
	}
}

func TestActiveTTSPresetPrefersDefaultThenFirst(t *testing.T) {
	c := &Config{TTSPresets: []TTSPreset{
		{Name: "omnivoice", Model: "omnivoice"},
		{Name: "pocket-tts", Model: "pocket-tts"},
	}}
	if p := c.ActiveTTSPreset(); p == nil || p.Name != "omnivoice" {
		t.Fatalf("without TTS_DEFAULT expected first preset, got %+v", p)
	}
	c.TTSDefault = "pocket-tts"
	if p := c.ActiveTTSPreset(); p == nil || p.Name != "pocket-tts" {
		t.Fatalf("expected TTS_DEFAULT preset, got %+v", p)
	}
	// Runtime pick beats the configured default.
	c.TTSActive = "omnivoice"
	if p := c.ActiveTTSPreset(); p == nil || p.Name != "omnivoice" {
		t.Fatalf("runtime pick should win, got %+v", p)
	}
}

func TestTTSVoiceUsesPresetAndFallsBackFormat(t *testing.T) {
	c := &Config{
		TTS_FORMAT: "mp3",
		TTSPresets: []TTSPreset{{
			Name: "pocket-tts", Model: "pocket-tts", Voice: "azelma",
			Speed: 1.2, // Format empty -> inherit TTS_FORMAT
		}},
	}
	got := c.TTSVoice()
	want := TTSVoiceSettings{Model: "pocket-tts", Voice: "azelma", Speed: 1.2, Format: "mp3"}
	if got != want {
		t.Errorf("TTSVoice() = %+v, want %+v", got, want)
	}
}

func TestTTSPresetByName(t *testing.T) {
	c := &Config{TTSPresets: []TTSPreset{{Name: "a"}, {Name: "b"}}}
	if p := c.TTSPresetByName("b"); p == nil || p.Name != "b" {
		t.Errorf("TTSPresetByName(b) = %+v", p)
	}
	if p := c.TTSPresetByName("missing"); p != nil {
		t.Errorf("TTSPresetByName(missing) = %+v, want nil", p)
	}
}
