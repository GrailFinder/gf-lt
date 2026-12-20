package config

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// EnvConfigPath is the environment variable that overrides the config path.
const EnvConfigPath = "GF_LT_CONFIG"

// (c *Config).ResolvePath expands ~ and resolves relative paths against the
// directory of the loaded config file.
func (c *Config) ResolvePath(p string) string {
	return resolvePath(p, c.ConfigDir)
}

// ConfigPathFromArgs extracts the -config value without using the flag
// package: config.toml is loaded in init(), before flag.Parse() runs. It
// understands "-config p", "--config p", "-config=p" and "--config=p".
func ConfigPathFromArgs(args []string) string {
	found := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-config" || a == "--config":
			if i+1 < len(args) {
				found = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "-config="):
			found = strings.TrimPrefix(a, "-config=")
		case strings.HasPrefix(a, "--config="):
			found = strings.TrimPrefix(a, "--config=")
		}
	}
	return found
}

// ResolveConfigPath returns the config file to load, in priority order:
//
//  1. -config <path> (args, without the program name)
//  2. $GF_LT_CONFIG
//  3. $XDG_CONFIG_HOME/gf-lt/config.toml
//  4. ~/.config/gf-lt/config.toml
//
// The current directory is deliberately never searched: running the installed
// binary inside a source checkout must not pick up that checkout's config.
// Use -config or GF_LT_CONFIG for dev runs (the Makefile does this).
func ResolveConfigPath(args []string) string {
	if p := ConfigPathFromArgs(args); p != "" {
		return resolvePath(p, "")
	}
	if p := os.Getenv(EnvConfigPath); p != "" {
		return resolvePath(p, "")
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "gf-lt", "config.toml")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "gf-lt", "config.toml")
}

// resolvePath expands ~, resolves relative paths against configDir, passes through absolutes.
func resolvePath(p, configDir string) string {
	if p == "" {
		return p
	}
	if strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if filepath.IsAbs(p) {
		return p
	}
	if configDir != "" {
		return filepath.Join(configDir, p)
	}
	return p
}

type MCPServerConfig struct {
	URL string `toml:"url"`
}

type ModelManagementConfig struct {
	VRAMFreeServers []string `toml:"VRAMFreeServers"`
}

// ProactiveConfig makes the bot start conversations on its own: while idle,
// a background ticker nudges her (see proactive.go) so she thinks up or
// writes a message to the user unprompted.
type ProactiveConfig struct {
	Enabled bool `toml:"Enabled"`
	// Interval is the base wait between nudges (e.g. "8m"). The actual wait
	// is jittered to Interval * uniform(0.75, 1.25) so it does not feel metronomic.
	Interval string `toml:"Interval"`
	// FirstAfter is the wait after startup before the first nudge (e.g. "90s").
	FirstAfter string `toml:"FirstAfter"`
	// MinIdle is how long the bot must have been quiet before a nudge fires (e.g. "90s").
	MinIdle string `toml:"MinIdle"`
	// Style selects how the nudge reaches the model:
	//   - "think" (default): a real think block is injected as the last
	//     assistant message and the round resumes from it. On a chat endpoint
	//     that is a finished turn, so the model answers it with a new message
	//     (consolidated into one assistant turn); no tools are exposed for
	//     that round. Cleanest history.
	//   - "tool": a tool-role message is injected; she responds to it.
	//   - "user": the nudge arrives as a plain user message (simplest fallback).
	Style string `toml:"Style"`
	// MaxPerDay caps nudges per calendar day; 0 = unlimited.
	MaxPerDay int `toml:"MaxPerDay"`
	// Messages optionally overrides the built-in nudge prompts. Templates may
	// use {{user}} and {{char}}.
	Messages []string `toml:"Messages"`
	// ContinueCue is appended to the end of the injected think block. Chat
	// servers prefill a trailing assistant message, and a thought that trails
	// off is often followed by an immediate EOS — she stays silent. A line that
	// resolves to speak ("enough thinking, time to write") makes the
	// continuation produce an actual message. Localized characters can override
	// it; set it to "" to disable.
	ContinueCue *string `toml:"ContinueCue"`
}

// DefaultContinueCue is used when [Proactive].ContinueCue is unset.
const DefaultContinueCue = "\nAlright, enough thinking. Time to just write the message:"

// ContinueCueText resolves the cue appended to the injected thought.
func (p *ProactiveConfig) ContinueCueText() string {
	if p.ContinueCue == nil {
		return DefaultContinueCue
	}
	return *p.ContinueCue
}

type Config struct {
	ChatAPI              string `toml:"ChatAPI"`
	CompletionAPI        string `toml:"CompletionAPI"`
	CurrentAPI           string
	CurrentModel         string `toml:"CurrentModel"`
	APIMap               map[string]string
	FetchModelNameAPI    string `toml:"FetchModelNameAPI"`
	ShowSys              bool   `toml:"ShowSys"`
	LogFile              string `toml:"LogFile"`
	UserRole             string `toml:"UserRole"`
	ToolRole             string `toml:"ToolRole"`
	ToolUse              bool   `toml:"ToolUse"`
	StripThinkingFromAPI bool   `toml:"StripThinkingFromAPI"`
	StoreThinking        *bool  `toml:"StoreThinking"` // nil = true; see ShouldStoreThinking
	ReasoningEffort      string `toml:"ReasoningEffort"`
	AssistantRole        string `toml:"AssistantRole"`
	SysDir               string `toml:"SysDir"`
	ChunkLimit           uint32 `toml:"ChunkLimit"`
	AutoScrollEnabled    bool   `toml:"AutoScrollEnabled"`
	// Automatic context compaction. When the estimated context reaches
	// CompactThresholdPercent of the model window, old messages are summarized
	// and replaced by a compact summary before the next request. AutoCompact nil
	// means true. CompactKeepTokens is the tail token budget kept unsummarized;
	// 0 derives it from the context window (about 20%).
	AutoCompact             *bool `toml:"AutoCompact"`
	CompactThresholdPercent int   `toml:"CompactThresholdPercent"`
	CompactKeepTokens       int   `toml:"CompactKeepTokens"`
	// Automatic retry on transient API failures (429, 408, 409, 5xx and
	// network errors). Retries use exponential backoff unless the server sends
	// Retry-After / Retry-After-Ms. Nil means the default; set APIMaxRetries to
	// 0 to disable retries.
	APIMaxRetries                 *int `toml:"APIMaxRetries"`
	APIRetryBaseDelayMs           *int `toml:"APIRetryBaseDelayMs"`
	APIRetryMaxDelayMs            *int `toml:"APIRetryMaxDelayMs"`
	WriteNextMsgAs                string
	WriteNextMsgAsCompletionAgent string
	SkipLLMResp                   bool
	DBPATH                        string                     `toml:"DBPATH"`
	FilePickerDir                 string                     `toml:"FilePickerDir"`
	FilePickerExts                string                     `toml:"FilePickerExts"`
	FSAllowOutOfRoot              bool                       `toml:"FSAllowOutOfRoot"`
	// YOLO skips the bash command policy entirely (vetoed and
	// confirmation-listed commands run without asking) and also allows file
	// tools to operate outside the workspace root. Toggle from the Ctrl+P
	// props table; off by default.
	YOLO                          bool                       `toml:"YOLO"`
	// AutoApproveDeleteDirs lists directories under which `rm` operands are
	// deleted without a confirmation prompt (e.g. ["/tmp"]). Only a command
	// whose every operand lies strictly inside one of these directories skips
	// the prompt; the veto list still applies first.
	AutoApproveDeleteDirs         []string                   `toml:"AutoApproveDeleteDirs"`
	ImagePreview                  bool                       `toml:"ImagePreview"`
	EnableMouse                   bool                       `toml:"EnableMouse"`
	MCPServers                    map[string]MCPServerConfig `toml:"MCPServers"`
	// embeddings
	EmbedURL           string `toml:"EmbedURL"`
	HFToken            string `toml:"HFToken"`
	EmbedModelPath     string `toml:"EmbedModelPath"`
	EmbedTokenizerPath string `toml:"EmbedTokenizerPath"`
	EmbedDims          int    `toml:"EmbedDims"`
	// rag settings
	RAGDir          string `toml:"RAGDir"`
	RAGBatchSize    int    `toml:"RAGBatchSize"`
	RAGWordLimit    uint32 `toml:"RAGWordLimit"`
	RAGOverlapWords uint32 `toml:"RAGOverlapWords"`
	// deepseek
	DeepSeekChatAPI       string `toml:"DeepSeekChatAPI"`
	DeepSeekCompletionAPI string `toml:"DeepSeekCompletionAPI"`
	DeepSeekToken         string `toml:"DeepSeekToken"`
	DeepSeekModel         string `toml:"DeepSeekModel"`
	ApiLinks              []string
	// openrouter
	OpenRouterChatAPI       string `toml:"OpenRouterChatAPI"`
	OpenRouterCompletionAPI string `toml:"OpenRouterCompletionAPI"`
	OpenRouterToken         string `toml:"OpenRouterToken"`
	OpenRouterModel         string `toml:"OpenRouterModel"`
	// opencode go (https://opencode.ai/docs/go)
	OpenCodeGoChatAPI   string `toml:"OpenCodeGoChatAPI"`
	OpenCodeGoModelsAPI string `toml:"OpenCodeGoModelsAPI"`
	OpenCodeGoToken     string `toml:"OpenCodeGoToken"`
	OpenCodeGoModel     string `toml:"OpenCodeGoModel"`
	OpenCodeGoSession   string `toml:"OpenCodeGoSession"`
	// TTS
	TTS_URL      string  `toml:"TTS_URL"`
	TTS_ENABLED  bool    `toml:"TTS_ENABLED"`
	TTS_SPEED    float32 `toml:"TTS_SPEED"`
	TTS_PROVIDER string  `toml:"TTS_PROVIDER"`
	TTS_LANGUAGE string  `toml:"TTS_LANGUAGE"`
	TTS_VOICE    string  `toml:"TTS_VOICE"`
	TTS_MODEL    string  `toml:"TTS_MODEL"`
	// audio.cpp voice cloning. TTS_VOICE_REF is a path the server reads directly;
	// TTS_REFERENCE_TEXT is the transcript of that audio and is REQUIRED by
	// OmniVoice clone (it answers HTTP 500 without it).
	TTS_VOICE_REF      string `toml:"TTS_VOICE_REF"`
	TTS_REFERENCE_TEXT string `toml:"TTS_REFERENCE_TEXT"`
	// TTS_FORMAT selects response_format. Defaults to wav, which is the only
	// audio/wav-only encoder audio.cpp exposes; set explicitly for other servers.
	TTS_FORMAT string `toml:"TTS_FORMAT"`
	// TTS_PRESETS is a list of selectable TTS models ([[TTS_PRESETS]] in
	// config.toml). When non-empty it replaces the flat TTS_MODEL/TTS_VOICE/
	// TTS_VOICE_REF/TTS_REFERENCE_TEXT/TTS_SPEED/TTS_FORMAT settings; the active
	// one is switched at runtime from the props table (ctrl+p).
	TTSPresets []TTSPreset `toml:"TTS_PRESETS"`
	// TTS_DEFAULT names the preset used at startup. Empty means the first one.
	TTSDefault string `toml:"TTS_DEFAULT"`
	// TTSActive is the runtime pick (session only, never read from disk).
	TTSActive string `toml:"-"`
	// STT
	STT_TYPE       string `toml:"STT_TYPE"` // OPENAI_COMPAT (alias: crispasr)
	STT_URL        string `toml:"STT_URL"`
	STT_SR         int    `toml:"STT_SR"`
	STT_ENABLED    bool   `toml:"STT_ENABLED"`
	ASR_MODEL      string `toml:"ASR_MODEL"`
	STT_SILENCE_MS int    `toml:"STT_SILENCE_MS"`
	// STT_LIVE_MODE turns finalized speech into an automatically sent message
	// (no escape press) and lets speech during a bot turn barge in. Tool use is
	// disabled while it is active. STT_MIN_SPEECH_MS is the shortest speech
	// burst the VAD will accept before emitting an utterance (default 200).
	STT_LIVE_MODE     bool `toml:"STT_LIVE_MODE"`
	STT_MIN_SPEECH_MS int  `toml:"STT_MIN_SPEECH_MS"`
	// character spefic contetx
	CharSpecificContextEnabled bool   `toml:"CharSpecificContextEnabled"`
	CharSpecificContextTag     string `toml:"CharSpecificContextTag"`
	AutoTurn                   bool   `toml:"AutoTurn"`
	DisableToolGuide           bool   `toml:"DisableToolGuide"`
	// DisableShellPassthrough sends tier-2 commands through gf-lt's built-in
	// ExecChain instead of a real shell. Off by default, because ExecChain is a
	// partial reimplementation: it does not expand globs, variables or command
	// substitution, and reports success when it silently gets them wrong.
	DisableShellPassthrough bool `toml:"DisableShellPassthrough"`
	// playwright browser
	PlaywrightEnabled bool `toml:"PlaywrightEnabled"`
	MemoryEnabled     bool `toml:"MemoryEnabled"`
	PlaywrightDebug   bool `toml:"PlaywrightDebug"` // !headless
	// CLI mode
	CLIMode       bool
	DaemonMode    bool // CLI: keep running after stdin closes (autostart/daemon use)
	UseNotifySend bool
	// Mission mode (auto issue solver)
	MissionMode           bool
	MissionIssueID        string
	MissionAgentCard      string
	MissionResumeFile     string
	MissionPMInterval     int
	MissionMaxFailures    int
	ConfigDir             string // directory of the loaded config file (set during LoadConfig)
	ExportDir             string // chat export directory (default: "chat_exports")
	MissionCheckpointFile string
	OutputFormat          string // "text" or "json" — applies to CLI and mission modes
	MissionOutputFormat   string // deprecated, use OutputFormat
	MissionQuiet          bool
	MissionToolsEnabled   bool                   `toml:"MissionToolsEnabled"`
	IssuesDir             string                 `toml:"IssuesDir"`
	ModelManagement       *ModelManagementConfig `toml:"ModelManagement"`
	DisableRoll           bool                   `toml:"DisableRoll"`
	// TimestampMode controls automatic date/time marker messages inserted
	// before or after each conversational (user/assistant) message:
	// "off" (default), "before", or "after". The marker is a separate
	// tool-role message stored in history and shown in the transcript.
	TimestampMode string `toml:"TimestampMode"`
	// TimestampFormat is a Go time layout used to render the marker.
	TimestampFormat string `toml:"TimestampFormat"`
	// Proactive drives the idle self-nudge ticker (see proactive.go).
	Proactive ProactiveConfig `toml:"Proactive"`
	// DefaultCard, if set and no -card flag was passed, is the syscard JSON
	// path loaded at startup (relative paths resolve against the config dir).
	DefaultCard string `toml:"DefaultCard"`
}

func LoadConfig(fn string) (*Config, error) {
	if fn == "" {
		fn = "config.toml"
	}
	config := &Config{}
	_, err := toml.DecodeFile(fn, &config)
	if err != nil {
		return nil, err
	}

	// Store config directory for resolving relative paths
	absFn, err := filepath.Abs(fn)
	if err == nil {
		config.ConfigDir = filepath.Dir(absFn)
	}

	// SysDir holds the installed cards, so it defaults to the config directory
	// rather than to the launch directory: `make install-data` puts the bundled
	// cards in <configdir>/sysprompts next to config.toml. Without the default,
	// a config.toml that omits SysDir looked for cards relative to wherever
	// gf-lt happened to be started.
	if config.SysDir == "" {
		config.SysDir = "sysprompts"
	}
	// Resolve relative paths against config directory
	config.SysDir = resolvePath(config.SysDir, config.ConfigDir)
	config.DBPATH = resolvePath(config.DBPATH, config.ConfigDir)
	config.LogFile = resolvePath(config.LogFile, config.ConfigDir)
	config.RAGDir = resolvePath(config.RAGDir, config.ConfigDir)
	config.EmbedModelPath = resolvePath(config.EmbedModelPath, config.ConfigDir)
	config.EmbedTokenizerPath = resolvePath(config.EmbedTokenizerPath, config.ConfigDir)
	config.ExportDir = resolvePath(config.ExportDir, config.ConfigDir)

	// Default FilePickerDir to current working directory if not set
	if config.FilePickerDir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			config.FilePickerDir = "."
		} else {
			config.FilePickerDir = cwd
		}
	}
	// Keep it absolute: "~" expands and relative values (notably "." from the
	// example config) resolve against the launch directory, so the shell
	// prompt and the tools' workspace root do not depend on when a path is
	// interpreted.
	config.FilePickerDir = resolvePath(config.FilePickerDir, "")
	if !filepath.IsAbs(config.FilePickerDir) {
		if abs, err := filepath.Abs(config.FilePickerDir); err == nil {
			config.FilePickerDir = abs
		}
	}
	// Resolve AutoApproveDeleteDirs once, so the policy check at tool-call
	// time compares cleaned absolute paths. Empty entries are dropped: they
	// would otherwise clean to "." and trust the whole working directory.
	if len(config.AutoApproveDeleteDirs) > 0 {
		dirs := make([]string, 0, len(config.AutoApproveDeleteDirs))
		for _, d := range config.AutoApproveDeleteDirs {
			d = strings.TrimSpace(d)
			if d == "" {
				continue
			}
			d = resolvePath(d, config.ConfigDir)
			if !filepath.IsAbs(d) {
				if abs, err := filepath.Abs(d); err == nil {
					d = abs
				}
			}
			dirs = append(dirs, filepath.Clean(d))
		}
		config.AutoApproveDeleteDirs = dirs
	}
	config.CurrentAPI = config.ChatAPI
	// OpenCode Go defaults (https://opencode.ai/docs/go)
	if config.OpenCodeGoChatAPI == "" {
		config.OpenCodeGoChatAPI = "https://opencode.ai/inference/go/openai/v1/chat/completions"
	}
	if config.OpenCodeGoModelsAPI == "" {
		config.OpenCodeGoModelsAPI = "https://opencode.ai/zen/go/v1/models"
	}
	config.APIMap = map[string]string{
		config.ChatAPI:                 config.CompletionAPI,
		config.CompletionAPI:           config.DeepSeekChatAPI,
		config.DeepSeekChatAPI:         config.DeepSeekCompletionAPI,
		config.DeepSeekCompletionAPI:   config.OpenRouterCompletionAPI,
		config.OpenRouterCompletionAPI: config.OpenRouterChatAPI,
		config.OpenRouterChatAPI:       config.OpenCodeGoChatAPI,
		config.OpenCodeGoChatAPI:       config.ChatAPI,
	}
	// check env if keys not in config
	if config.OpenRouterToken == "" {
		config.OpenRouterToken = os.Getenv("OPENROUTER_API_KEY")
	}
	if config.DeepSeekToken == "" {
		config.DeepSeekToken = os.Getenv("DEEPSEEK_API_KEY")
	}
	if config.OpenCodeGoToken == "" {
		config.OpenCodeGoToken = os.Getenv("OPENCODE_API_KEY")
	}
	// Build ApiLinks slice with only non-empty API links
	// Only include DeepSeek APIs if DeepSeekToken is provided
	if config.DeepSeekToken != "" {
		if config.DeepSeekChatAPI != "" {
			config.ApiLinks = append(config.ApiLinks, config.DeepSeekChatAPI)
		}
		if config.DeepSeekCompletionAPI != "" {
			config.ApiLinks = append(config.ApiLinks, config.DeepSeekCompletionAPI)
		}
	}
	// Only include OpenRouter APIs if OpenRouterToken is provided
	if config.OpenRouterToken != "" {
		if config.OpenRouterChatAPI != "" {
			config.ApiLinks = append(config.ApiLinks, config.OpenRouterChatAPI)
		}
		if config.OpenRouterCompletionAPI != "" {
			config.ApiLinks = append(config.ApiLinks, config.OpenRouterCompletionAPI)
		}
	}
	// Only include OpenCode Go if a token is provided
	if config.OpenCodeGoToken != "" && config.OpenCodeGoChatAPI != "" {
		config.ApiLinks = append(config.ApiLinks, config.OpenCodeGoChatAPI)
	}
	// Always include basic APIs
	if config.ChatAPI != "" {
		config.ApiLinks = append(config.ApiLinks, config.ChatAPI)
	}
	if config.CompletionAPI != "" {
		config.ApiLinks = append(config.ApiLinks, config.CompletionAPI)
	}
	if config.RAGDir == "" {
		config.RAGDir = resolvePath("ragimport", config.ConfigDir)
	}
	if config.ExportDir == "" {
		config.ExportDir = resolvePath("chat_exports", config.ConfigDir)
	}
	// Mission mode defaults
	if config.MissionPMInterval == 0 {
		config.MissionPMInterval = 75
	}
	if config.MissionMaxFailures == 0 {
		config.MissionMaxFailures = 3
	}
	if config.OutputFormat == "" {
		config.OutputFormat = config.MissionOutputFormat
	}
	if config.OutputFormat == "" {
		config.OutputFormat = "text"
	}
	config.MissionOutputFormat = config.OutputFormat // sync deprecated field
	if config.IssuesDir == "" {
		if envDir := os.Getenv("GF_LT_ISSUES_DIR"); envDir != "" {
			config.IssuesDir = envDir
		} else {
			config.IssuesDir = resolvePath("./issues", config.ConfigDir)
		}
	}
	// Timestamp markers default to off; accept only the documented modes.
	config.TimestampMode = strings.ToLower(strings.TrimSpace(config.TimestampMode))
	switch config.TimestampMode {
	case "before", "after":
	default:
		config.TimestampMode = "off"
	}
	if config.TimestampFormat == "" {
		config.TimestampFormat = DefaultTimestampFormat
	}
	// if any value is empty fill with default
	return config, nil
}

// DefaultTimestampFormat is the Go time layout used for message timestamp
// markers when [TimestampFormat] is not set. It matches the bare bracket form
// used by proactive nudge time markers.
const DefaultTimestampFormat = "[2006-01-02 15:04]"

// TTSPreset is one selectable text-to-speech model definition.
type TTSPreset struct {
	Name          string  `toml:"Name"`
	Model         string  `toml:"Model"`
	Voice         string  `toml:"Voice"`
	VoiceRef      string  `toml:"VoiceRef"`
	ReferenceText string  `toml:"ReferenceText"`
	Speed         float32 `toml:"Speed"`
	Format        string  `toml:"Format"`
}

// TTSVoiceSettings is the resolved per-request TTS configuration.
type TTSVoiceSettings struct {
	Model         string
	Voice         string
	VoiceRef      string
	ReferenceText string
	Speed         float32
	Format        string
}

// TTSPresetByName returns the preset with the given name, or nil.
func (c *Config) TTSPresetByName(name string) *TTSPreset {
	for i := range c.TTSPresets {
		if c.TTSPresets[i].Name == name {
			return &c.TTSPresets[i]
		}
	}
	return nil
}

// ActiveTTSPreset resolves the preset in effect: the runtime pick (TTSActive),
// else TTS_DEFAULT, else the first preset. Returns nil when no presets are
// configured, in which case the flat TTS_* settings apply.
func (c *Config) ActiveTTSPreset() *TTSPreset {
	if len(c.TTSPresets) == 0 {
		return nil
	}
	name := c.TTSActive
	if name == "" {
		name = c.TTSDefault
	}
	if p := c.TTSPresetByName(name); p != nil {
		return p
	}
	return &c.TTSPresets[0]
}

// TTSVoice returns the effective voice settings: the active preset when
// presets are configured, otherwise the flat TTS_* keys.
func (c *Config) TTSVoice() TTSVoiceSettings {
	if p := c.ActiveTTSPreset(); p != nil {
		format := p.Format
		if format == "" {
			format = c.TTS_FORMAT
		}
		return TTSVoiceSettings{
			Model:         p.Model,
			Voice:         p.Voice,
			VoiceRef:      p.VoiceRef,
			ReferenceText: p.ReferenceText,
			Speed:         p.Speed,
			Format:        format,
		}
	}
	return TTSVoiceSettings{
		Model:         c.TTS_MODEL,
		Voice:         c.TTS_VOICE,
		VoiceRef:      c.TTS_VOICE_REF,
		ReferenceText: c.TTS_REFERENCE_TEXT,
		Speed:         c.TTS_SPEED,
		Format:        c.TTS_FORMAT,
	}
}

// ShouldStoreThinking reports whether thinking blocks are kept in the chat
// history (chatBody, storage, display). This is independent of
// StripThinkingFromAPI, which only controls what is sent to the LLM.
// Unset in config means true, so thinking is stored by default.
func (c *Config) ShouldStoreThinking() bool {
	if c.StoreThinking == nil {
		return true
	}
	return *c.StoreThinking
}

// ShouldAutoCompact reports whether automatic context compaction is enabled.
// Unset in config means true.
func (c *Config) ShouldAutoCompact() bool {
	if c.AutoCompact == nil {
		return true
	}
	return *c.AutoCompact
}

// Defaults for the chat API retry policy (mirrors pi's agent-level retry
// defaults: 3 retries, 2s base exponential delay, 60s cap).
const (
	DefaultAPIMaxRetries       = 3
	DefaultAPIRetryBaseDelayMs = 2000
	DefaultAPIRetryMaxDelayMs  = 60000
)

// APIRetryMaxRetries returns how many times a failed chat API request is
// retried. Nil means the default (3); negative values are treated as 0.
func (c *Config) APIRetryMaxRetries() int {
	if c.APIMaxRetries == nil {
		return DefaultAPIMaxRetries
	}
	if *c.APIMaxRetries < 0 {
		return 0
	}
	return *c.APIMaxRetries
}

// APIRetryBaseDelay returns the initial backoff delay. Nil means 2000ms.
func (c *Config) APIRetryBaseDelay() time.Duration {
	ms := DefaultAPIRetryBaseDelayMs
	if c.APIRetryBaseDelayMs != nil {
		ms = *c.APIRetryBaseDelayMs
	}
	if ms < 0 {
		ms = 0
	}
	return time.Duration(ms) * time.Millisecond
}

// APIRetryMaxDelay returns the maximum backoff delay. Nil means 60000ms;
// 0 disables the cap.
func (c *Config) APIRetryMaxDelay() time.Duration {
	ms := DefaultAPIRetryMaxDelayMs
	if c.APIRetryMaxDelayMs != nil {
		ms = *c.APIRetryMaxDelayMs
	}
	if ms < 0 {
		ms = 0
	}
	return time.Duration(ms) * time.Millisecond
}

// APIRetryDelay returns the exponential backoff delay before retry attempt
// (1-based: base, 2*base, 4*base, ...), capped at APIRetryMaxDelay unless the
// cap is disabled (0).
func (c *Config) APIRetryDelay(attempt int) time.Duration {
	base := c.APIRetryBaseDelay()
	if base <= 0 || attempt < 1 {
		return 0
	}
	max := c.APIRetryMaxDelay()
	delay := base
	for i := 1; i < attempt; i++ {
		if max > 0 && delay >= max {
			return max
		}
		if delay > (1<<62)/2 {
			delay = 1 << 62
		} else {
			delay *= 2
		}
	}
	if max > 0 && delay > max {
		delay = max
	}
	return delay
}
