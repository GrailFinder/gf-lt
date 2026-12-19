package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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

// TestLoadConfigAutoApproveDeleteDirs checks the directory list is normalized
// to cleaned absolute paths and empty entries are dropped (they would clean to
// "." and trust the whole launch directory).
func TestLoadConfigAutoApproveDeleteDirs(t *testing.T) {
	dir := t.TempDir()
	fn := filepath.Join(dir, "config.toml")
	body := "ChatAPI = \"http://localhost:8080/v1/chat/completions\"\n" +
		"AutoApproveDeleteDirs = [\"/tmp/\", \"  \", \"scratch\", \"~/scratch\"]\n"
	if err := os.WriteFile(fn, []byte(body), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := LoadConfig(fn)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	home, _ := os.UserHomeDir()
	want := []string{"/tmp", filepath.Join(dir, "scratch"), filepath.Join(home, "scratch")}
	if len(cfg.AutoApproveDeleteDirs) != len(want) {
		t.Fatalf("AutoApproveDeleteDirs = %q, want %q", cfg.AutoApproveDeleteDirs, want)
	}
	for i := range want {
		if cfg.AutoApproveDeleteDirs[i] != want[i] {
			t.Errorf("AutoApproveDeleteDirs[%d] = %q, want %q", i, cfg.AutoApproveDeleteDirs[i], want[i])
		}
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

func intPtr(v int) *int { return &v }

func TestAPIRetryDefaultsAndBackoff(t *testing.T) {
	c := &Config{}
	if got := c.APIRetryMaxRetries(); got != DefaultAPIMaxRetries {
		t.Errorf("default APIRetryMaxRetries = %d, want %d", got, DefaultAPIMaxRetries)
	}
	wantDelays := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, 60 * time.Second, 60 * time.Second}
	for i, want := range wantDelays {
		if got := c.APIRetryDelay(i + 1); got != want {
			t.Errorf("APIRetryDelay(%d) = %v, want %v", i+1, got, want)
		}
	}

	c.APIMaxRetries = intPtr(0)
	if got := c.APIRetryMaxRetries(); got != 0 {
		t.Errorf("explicit 0 APIRetryMaxRetries = %d, want 0", got)
	}

	c.APIRetryBaseDelayMs = intPtr(100)
	c.APIRetryMaxDelayMs = intPtr(500)
	if got := c.APIRetryDelay(1); got != 100*time.Millisecond {
		t.Errorf("overridden base delay = %v, want 100ms", got)
	}
	if got := c.APIRetryDelay(3); got != 400*time.Millisecond {
		t.Errorf("attempt 3 delay = %v, want 400ms", got)
	}
	if got := c.APIRetryDelay(4); got != 500*time.Millisecond {
		t.Errorf("capped delay = %v, want 500ms", got)
	}

	// A zero max delay disables the cap.
	c.APIRetryMaxDelayMs = intPtr(0)
	if got := c.APIRetryDelay(4); got != 800*time.Millisecond {
		t.Errorf("uncapped attempt 4 delay = %v, want 800ms", got)
	}

	c.APIRetryBaseDelayMs = intPtr(0)
	if got := c.APIRetryDelay(1); got != 0 {
		t.Errorf("zero base delay = %v, want 0", got)
	}
}

func TestLoadConfigAPIRetryKeys(t *testing.T) {
	dir := t.TempDir()
	fn := filepath.Join(dir, "config.toml")
	content := `ChatAPI = "http://localhost:8080/v1/chat/completions"
APIMaxRetries = 5
APIRetryBaseDelayMs = 100
APIRetryMaxDelayMs = 2000
`
	if err := os.WriteFile(fn, []byte(content), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := LoadConfig(fn)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if got := cfg.APIRetryMaxRetries(); got != 5 {
		t.Errorf("APIRetryMaxRetries = %d, want 5", got)
	}
	if got := cfg.APIRetryDelay(2); got != 200*time.Millisecond {
		t.Errorf("APIRetryDelay(2) = %v, want 200ms", got)
	}
	if got := cfg.APIRetryDelay(10); got != 2000*time.Millisecond {
		t.Errorf("APIRetryDelay(10) = %v, want 2000ms cap", got)
	}
}
