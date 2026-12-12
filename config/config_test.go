package config

import (
	"os"
	"path/filepath"
	"testing"
)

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

func TestConfigPathFromArgs(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"-config", "/a.toml"}, "/a.toml"},
		{[]string{"--config", "/b.toml"}, "/b.toml"},
		{[]string{"-config=/c.toml"}, "/c.toml"},
		{[]string{"--config=/d.toml"}, "/d.toml"},
		{[]string{"-model", "x"}, ""},
		{[]string{"-config"}, ""},
		{[]string{"-config", "/a.toml", "-config", "/b.toml"}, "/b.toml"},
	}
	for _, tt := range tests {
		if got := ConfigPathFromArgs(tt.args); got != tt.want {
			t.Errorf("ConfigPathFromArgs(%q) = %q, want %q", tt.args, got, tt.want)
		}
	}
}

func TestResolveConfigPathPrecedence(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(home, "xdg")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv(EnvConfigPath, "/env/config.toml")

	if got, want := ResolveConfigPath([]string{"-config", "/flag/config.toml"}), "/flag/config.toml"; got != want {
		t.Errorf("flag should win: got %q, want %q", got, want)
	}
	if got, want := ResolveConfigPath([]string{"-config", "~/dev.toml"}), filepath.Join(home, "dev.toml"); got != want {
		t.Errorf("flag should expand ~: got %q, want %q", got, want)
	}
	if got, want := ResolveConfigPath(nil), "/env/config.toml"; got != want {
		t.Errorf("env should win over home: got %q, want %q", got, want)
	}

	t.Setenv(EnvConfigPath, "")
	if got, want := ResolveConfigPath(nil), filepath.Join(xdg, "gf-lt", "config.toml"); got != want {
		t.Errorf("XDG fallback: got %q, want %q", got, want)
	}

	t.Setenv("XDG_CONFIG_HOME", "")
	if got, want := ResolveConfigPath(nil), filepath.Join(home, ".config", "gf-lt", "config.toml"); got != want {
		t.Errorf("HOME fallback: got %q, want %q", got, want)
	}
}

// TestLoadConfigSysDirDefaultsToConfigDir: cards live next to config.toml
// (make install-data puts them in <configdir>/sysprompts), so an omitted SysDir
// must resolve there rather than against the launch directory.
func TestLoadConfigSysDirDefaultsToConfigDir(t *testing.T) {
	dir := t.TempDir()
	fn := filepath.Join(dir, "config.toml")
	// Minimal config: only the required ChatAPI key, no SysDir.
	if err := os.WriteFile(fn, []byte("ChatAPI = \"http://localhost:8080/v1/chat/completions\"\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := LoadConfig(fn)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if want := filepath.Join(dir, "sysprompts"); cfg.SysDir != want {
		t.Errorf("SysDir = %q, want %q", cfg.SysDir, want)
	}

	// An explicit relative SysDir still resolves against the config dir.
	if err := os.WriteFile(fn, []byte("ChatAPI = \"http://localhost:8080/v1/chat/completions\"\nSysDir = \"cards\"\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err = LoadConfig(fn)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if want := filepath.Join(dir, "cards"); cfg.SysDir != want {
		t.Errorf("SysDir = %q, want %q", cfg.SysDir, want)
	}
}
