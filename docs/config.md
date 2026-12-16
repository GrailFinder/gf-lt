# Configuration Guide

This document explains how to set up and configure the application using the `config.toml` file. The configuration file controls various aspects of the application including API endpoints, roles, RAG settings, TTS/STT features, and more.

## Getting Started

1. Copy the example configuration file:
   ```bash
   cp config.example.toml config.toml
   ```

2. Edit the `config.toml` file to match your requirements.

### Where the config file is read from

gf-lt resolves the config file in this order:

1. `-config <path>` command-line flag;
2. `GF_LT_CONFIG` environment variable;
3. `$XDG_CONFIG_HOME/gf-lt/config.toml`, falling back to
   `~/.config/gf-lt/config.toml`.

The current directory is never searched. The installed binary therefore always
uses your home config, even when you start it inside a source checkout. For dev
runs, either use `make run` (which passes `-config ./config.toml`) or set the
environment variable:

```bash
GF_LT_CONFIG=./config.toml ./gf-lt
```

When no file is found at the resolved path, gf-lt exits with the path it tried
and does not fall back to another location.

## Configuration Options

### API Settings

#### llama.cpp
- **ChatAPI**: The endpoint for chat completions API. This is the primary API used for chat interactions.
- **CompletionAPI**: The endpoint for completion API. Used as an alternative to the chat API.

#### FetchModelNameAPI (`"http://localhost:8080/v1/models"`)
- The endpoint to fetch available models from the API provider.

#### DeepSeek Settings
- **DeepSeekChatAPI**: The endpoint for DeepSeek chat API. Default: `"https://api.deepseek.com/chat/completions"`
- **DeepSeekCompletionAPI**: The endpoint for DeepSeek completion API. Default: `"https://api.deepseek.com/beta/completions"`
- **DeepSeekModel**: The model to use with DeepSeek API. Default: `"deepseek-reasoner"`
- **DeepSeekToken**: Your DeepSeek API token. Uncomment and set this value to enable DeepSeek features.

#### OpenRouter Settings
- **OpenRouterChatAPI**: The endpoint for OpenRouter chat API. Default: `"https://openrouter.ai/api/v1/chat/completions"`
- **OpenRouterCompletionAPI**: The endpoint for OpenRouter completion API. Default: `"https://openrouter.ai/api/v1/completions"`
- **OpenRouterToken**: Your OpenRouter API token. Uncomment and set this value to enable OpenRouter features.

#### OpenCode Go Settings

[OpenCode Go](https://opencode.ai/docs/go) is a subscription gateway that serves
coding models through an OpenAI-compatible API. It is enabled when a token is
available in `OpenCodeGoToken` or the `OPENCODE_API_KEY` environment variable.

- **OpenCodeGoChatAPI**: The endpoint for OpenCode Go chat completions. Default: `"https://opencode.ai/inference/go/openai/v1/chat/completions"`
- **OpenCodeGoModelsAPI**: The endpoint used to list available models. Default: `"https://opencode.ai/zen/go/v1/models"`
- **OpenCodeGoToken**: Your OpenCode Go API key. Uncomment and set this value, or set `OPENCODE_API_KEY`.
- **OpenCodeGoModel**: Default model to use when `-model` is not passed (e.g. `"glm-5.3-flash"`). If empty, the first model returned by `OpenCodeGoModelsAPI` is used.
- **OpenCodeGoSession**: Optional fixed value for the `x-opencode-session` header. OpenCode Go asks clients to send a stable session id per conversation; by default gf-lt derives one from the current chat name.

The OpenCode Go endpoint requires the `x-opencode-session` header in addition to
the bearer token; gf-lt sends it automatically. Model ids in the OpenCode Go
config use the form `opencode-go/<model-id>`, but with gf-lt you pass the bare
`<model-id>` (e.g. `-model glm-5.3-flash`).

### Role Settings

#### UserRole (`"user"`)
- The role identifier for user messages in the conversation.

#### ToolRole (`"tool"`)
- The role identifier for tool responses in the conversation.

#### AssistantRole (`"assistant"`)
- The role identifier for assistant responses in the conversation.

### Autostart & Proactive Mode

Proactive mode is part of the app: there is no service, timer or external
scheduler. Start `gf-lt` and it runs — in the TUI, or headless in CLI mode —
until you stop it. Every setting below can also be changed while it runs, in the
props table (`Ctrl+P` → "Proactive").

#### DefaultCard (`""`)
- Character card to load at startup when `-card` is not passed (both TUI and
  CLI modes). Relative paths resolve against the `config.toml` directory.
  Example: `DefaultCard = "sysprompts/gemma-chan.json"` — then a bare `gf-lt
  -continue` starts that character.

#### -daemon flag (CLI)
- `gf-lt -cli -daemon -continue` keeps running after stdin closes, instead of
  exiting. Combined with `DefaultCard` this is a headless setup: the character
  stays loaded and keeps writing her own messages (below). Use it when you
  start `gf-lt` from your own autostart entry (a desktop `.desktop` file, your
  own service, `tmux new -d …`) rather than in a terminal you look at.

#### [Proactive]
- While idle, the bot periodically nudges herself to start the conversation
  ("hmm... it's been a little while since I last talked to {{user}}...").
  The nudge is a hidden round: no user message is shown, she simply continues
  as if she thought of it herself. Her reply goes through the normal output
  path — the chat window in the TUI, stdout in CLI, TTS if `TTS_ENABLED`.
- The props table (`Ctrl+P`) carries the same switches (`Proactive enabled`,
  `Nudge style`, `Nudge interval`, `First nudge after start`, `Min quiet time`,
  `Max nudges per day`). The tunings are listed only while `Proactive enabled`
  is `Yes`; switching it off folds them away. Changes apply immediately — the
  ticker re-reads them, so enabling/disabling does not need a restart. Invalid
  values fall back to the defaults and are logged; the values themselves are not
  written back to `config.toml`, so edit it too if you want them to survive a
  restart.
- The nudge is stored as a real think block, not pseudo `think`/`/think`
  markers, so everything that understands thinking applies to it: `Alt+T`
  collapses it, `StoreThinking = false` drops it, and
  `StripThinkingFromAPI` keeps it out of later requests.
- `llama-server` prefills a trailing assistant message by default
  (`--prefill-assistant`, opt out with `--no-prefill-assistant`), so the model
  continues right after the injected block and writes her message; no extra
  request field is needed. A server that treats it as a completed turn (or runs
  with prefill off) answers it with a fresh turn instead. Either way both turns
  are consolidated into one assistant message in history, so the round looks
  like a normal thinking reply.
- Measured on a 27B with the production template: prefill after a thought that
  trails off ends the turn immediately in ~7/12 cases (silent nudge). The
  `ContinueCue` line is what makes the continuation produce a message (~0/12).
- Nudges are replayed to the server as a normal request, so llama-server's limit
  of one trailing assistant message matters: consecutive assistant messages are
  consolidated before every request, which is what keeps the nudge legal.
- A nudge round that comes back empty (model down, empty answer, thinking only)
  does not accumulate: the next nudge replaces that unanswered thought instead
  of appending a second one, so the history never grows a pile of orphans.

| Key | Default | Meaning |
|---|---|---|
| `Enabled` | `false` | master switch |
| `Interval` | `"10m"` | minimum gap between nudges, jittered to [0.75x, 1.25x) so it never feels metronomic |
| `FirstAfter` | `"90s"` | wait after startup before the first nudge |
| `MinIdle` | `"10m"` | quiet period the conversation (either side) needs before she starts one — also the retry gap after an unanswered nudge |
| `Style` | `"think"` | `think` = inject an assistant think block and resume (she reads her own thought and answers it); `tool` = inject a tool-role line; `user` = inject a user-role line (least seamless) |
| `MaxPerDay` | `0` | per-day cap on nudges (`0` = unlimited) |
| `Messages` | built-in | optional override list of nudge prompts; `{{user}}` / `{{char}}` are substituted |
| `ContinueCue` | `"Alright, enough thinking. Time to just write the message:"` | appended inside the injected thought. Prefill ends the turn immediately after a thought that trails off (measured ~7/12 silent), so a line that resolves to speak is what turns it into a message; set `""` to disable, or translate it for non-English characters |

Timing: a nudge only fires once the conversation has been quiet for `MinIdle`,
and the ticker sleeps exactly until that moment instead of nudging on a fixed
cadence — a short `MinIdle` (the old `90s` default) is what made nudges land in
the middle of an active session whenever the user paused to read. After a nudge
the same quiet period applies again (and at least `Interval`), so an unanswered
nudge is retried every `max(MinIdle, Interval)`.

Gates: never nudges while a round is in flight, in mission mode, or in live
STT mode. The gate is re-checked on the chat goroutine too, so a nudge that
queued up behind a user round is dropped when the user spoke again instead of
being injected mid-session. Nudges are logged to `LogFile` with
`msg="proactive nudge sent"` (or `msg="proactive nudge dropped"` when one is
discarded, and `msg="proactive settings applied"` when the props table changes
them) — the logger does not write to stdout, so in CLI mode watch the file, e.g.
`tail -f ~/.config/gf-lt/log.txt | grep -i proactive`.

### Display and Logging Settings

#### ShowSys (`true`)
- Whether to show system and tool messages in the chat interface.

#### LogFile (`"log.txt"`)
- The file path where application logs will be stored.

#### SysDir (`"sysprompts"`)
- Directory containing system prompt templates (character cards). Cards may be PNG files with embedded metadata or plain JSON card files. New cards can also be created from the TUI: `Ctrl+S` -> `+ create new card` (see [the RP tutorial](tutorial_rp.md#creating-a-card-inside-gf-lt)).
- Relative values resolve against the `config.toml` directory, and an omitted
  key defaults to `sysprompts` there too — so the installed cards are found
  whatever directory `gf-lt` is started from. The `"filepath"` recorded inside
  a card is not used to locate it: a loaded card always points at the file in
  `SysDir` it was read from.

### Message Timestamps

#### TimestampMode (`"off"`)
- Automatically insert a date/time marker **before** or **after** each
  user/assistant message: `"off"`, `"before"`, or `"after"`.
- The marker is a separate tool-role message (for example
  `[2026-11-09 14:33]`) stored in history, included in exports, and shown in
  the transcript even when tool messages are collapsed.
- Switch it at runtime from the props table (**Ctrl+P** → `Message timestamps`).
  The props-table choice is session-only; change `config.toml` for a permanent
  default.
- Existing history is not retroactively stamped: only messages created while a
  mode is active get a marker.
- Assistant messages that emit tool calls are marked only after the whole turn
  completes, so a marker never sits between a tool call and its result.

#### TimestampFormat (`"[2006-01-02 15:04]"`)
- Go time layout used to render the marker (see the `time` package layout
  reference). The default matches the bare bracket format used by proactive
  nudge timestamps. Editable at runtime from the props table
  (**Ctrl+P** → `Timestamp format`, shown only when `TimestampMode` is not
  `"off"`).

### Content and Performance Settings

#### ChunkLimit (`100000`)
- Maximum size of text chunks to recieve per request from llm provider. Mainly exists to prevent infinite spam of random or repeated tokens when model starts hallucinating.

#### AutoScrollEnabled (`true`)
- Whether to automatically scroll chat window while llm streams its repsonse.

#### AutoCompact (`true`)
- Automatic context compaction, enabled by default in every mode (TUI, CLI, mission). Before a request is sent, if the estimated context reaches `CompactThresholdPercent` of the model window, older messages are summarized by the LLM into one system message and replaced in the history. Leading system messages (card/mission prompt) are preserved, and the cut never splits a tool call from its result. Set to `false` to disable.

#### CompactThresholdPercent (`90`)
- Percentage of the model's context window at which automatic compaction triggers (1-100).

#### CompactKeepTokens (`0`)
- Token budget of the most recent history kept unsummarized. `0` derives it from the context window (about 20%); set an explicit value to override.

### RAG (Retrieval Augmented Generation) Settings

#### EmbedURL (`"http://localhost:8082/v1/embeddings"`)
- The endpoint for embedding API, used for RAG (Retrieval Augmented Generation) functionality.

#### RAGBatchSize (`1`)
- Number of documents to process in each RAG batch.

#### RAGWordLimit (`80`)
- Maximum number of words in a batch to tokenize and store.

#### RAGDir (`"ragimport"`)
- Directory containing documents for RAG processing.

#### HFToken (`""`)
- Hugging Face token for accessing models and embeddings. In case your embedding model is hosted on hf.


### Text-to-Speech (TTS) Settings

See [docs/audio.md](audio.md) for the full picture (server setup, cloning,
VRAM unloading, troubleshooting). Quick reference:

#### TTS_ENABLED (`false`)
- Enable or disable text-to-speech functionality.

#### TTS_PROVIDER (`"openai"`)
- TTS backend: `"openai"` / `"kokoro"` / `"audiocpp"` (any OpenAI-compatible
  `/v1/audio/speech` server), or `"google"` (Google Translate TTS, local playback,
  speed + `TTS_LANGUAGE` only).

#### TTS_URL (`"http://localhost:8880/v1/audio/speech"`)
- The endpoint for the TTS API (OpenAI `/v1/audio/speech` format).

#### TTS_PRESETS (`[]`)
- A list of selectable TTS models defined as `[[TTS_PRESETS]]` array-of-tables.
  **When non-empty it replaces the flat `TTS_MODEL` / `TTS_VOICE` /
  `TTS_VOICE_REF` / `TTS_REFERENCE_TEXT` / `TTS_SPEED` / `TTS_FORMAT` keys.**
  Switch the active one at runtime from the props table (**Ctrl+P** → `TTS model`,
  shown only while `TTS_ENABLED` is on).
  Fields per preset: `Name`, `Model`, `Voice`, `VoiceRef`, `ReferenceText`,
  `Speed`, `Format`.
- Place the `[[TTS_PRESETS]]` blocks at the **end** of `config.toml`: an
  array-of-tables changes the TOML table context, so top-level keys after it
  would be parsed as preset fields.

#### TTS_DEFAULT (`""`)
- Name of the preset used at startup. Empty means the first preset. The runtime
  pick from the props table is session-only and is not written back here.

#### TTS_VOICE (`""`)
- Voice name passed to the OpenAI-compatible TTS API. Used only when no presets
  are defined, or as a preset's `Voice`. Examples: `"af_bella"`, `"alloy"`,
  `"echo"`, `"azelma"`. If empty, the server default is used.

#### TTS_MODEL (`""`)
- Model name passed to the OpenAI-compatible TTS API. Must match an `id` in the
  server's `server.json`. Defaults to `"tts-1"` if empty.

#### TTS_VOICE_REF (`""`) / TTS_REFERENCE_TEXT (`""`)
- Voice cloning: a server-side path to reference audio plus its transcript.
  Setting `VoiceRef` switches gf-lt to the cloning path and omits `voice`.
  OmniVoice requires `ReferenceText` (HTTP 500 without it). Leave `VoiceRef`
  empty for a plain preset voice.

#### TTS_SPEED (`1.2`)
- Playback speed (1.0 is normal). Only sent when > 0. Models that reject runtime
  style controls (e.g. PocketTTS) get no `speed`; gf-lt also learns a rejection
  automatically and retries without it.

#### TTS_FORMAT (`"wav"`)
- `response_format`. audio.cpp (OmniVoice, PocketTTS) only encodes WAV.

#### TTS_LANGUAGE (`"en"`)
- Language code for TTS (used with `google` provider).
  - Examples: `"en"` (English), `"es"` (Spanish), `"fr"` (French)
  - See Google Translate TTS documentation for supported languages.

### Speech-to-Text (STT) Settings

See [docs/audio.md](audio.md) for mic behavior, live mode and tuning.

#### STT_ENABLED (`false`)
- Enable or disable speech-to-text functionality.

#### STT_TYPE (`"OPENAI_COMPAT"`)
- Type of STT engine. `"OPENAI_COMPAT"` is the only backend; it speaks the OpenAI
  `POST /v1/audio/transcriptions` API, so any compatible server works (CrispASR in
  `--server` mode, whisper.cpp's `whisper-server`, etc.). Aliases: `openai_compat`, `crispasr`.

#### STT_URL (`"http://localhost:8085"`)
- Base URL of the STT server. `/v1/audio/transcriptions` is appended automatically, so give
  the bare host:port, not the full path.

#### STT_SR (`16000`)
- Sample rate for mic recording.

#### STT_SILENCE_MS (`1000`)
- Silence duration (ms) that ends a spoken segment, triggering transcription.
  Lower = snappier but more mid-sentence splits.

#### STT_MIN_SPEECH_MS (`200`)
- Shortest speech burst accepted as an utterance. Shorter bursts (clicks,
  knocks) are dropped instead of transcribed.

#### STT_LIVE_MODE (`false`)
- Start in **live conversation mode** (toggle at runtime with **F11**): finalized
  speech is sent automatically, speech during a bot turn barges in (aborts the
  LLM stream and cuts TTS), and tool use is disabled while active. Use
  headphones, or the bot's own TTS will trigger barge-in.

### Database and File Settings

#### DBPATH (`"gflt.db"`)
- Path to the SQLite database file used for storing conversation history and other data.

#### FilePickerDir (`"."`)
- Directory where the file picker starts and where relative paths in coding assistant file tools (file_read, file_write, etc.) are resolved against. Use absolute paths (starting with `/`) to bypass this.

#### EnableMouse (`false`)
- Enable or disable mouse support in the UI. When set to `true`, allows clicking buttons and interacting with UI elements using the mouse, but prevents the terminal from handling mouse events normally (such as selecting and copying text). When set to `false`, enables default terminal behavior allowing you to select and copy text, but disables mouse interaction with UI elements.

### Character-Specific Context Settings (/completion only)

[character specific context page for more info](./char-specific-context.md)

#### CharSpecificContextEnabled (`true`)
- Enable or disable character-specific context functionality.

#### CharSpecificContextTag (`"@"`)
- The tag prefix used to reference character-specific context in messages.

#### AutoTurn (`true`)
- Enable or disable automatic turn detection/switching.

### Additional Features

Those could be switched in program, but also bould be setup in config.

#### ToolUse
- Enable or disable explanation of tools to llm, so it could use them.

#### Playwright Browser Automation
These settings enable browser automation tools available to the LLM.

- **PlaywrightEnabled** (`false`)
  - Enable or disable Playwright browser automation tools for the LLM. When enabled, the LLM can use tools like `pw_browser`, `pw_close`, and `pw_status` to automate browser interactions.

- **PlaywrightDebug** (`false`)
  - Enable debug mode for Playwright browser. When set to `true`, the browser runs in visible (non-headless) mode, displaying the GUI for debugging purposes. When `false`, the browser runs in headless mode by default.

### StripThinkingFromAPI (`true`)
- Controls only what is *sent to the LLM*. When `true`, `<think>` blocks are removed from
  assistant messages in outgoing requests (saves tokens; the blocks remain in local chat
  history and display). Set to `false` to keep thinking in the context sent to the model —
  some reasoning models follow instructions better when their previous thinking is preserved.

### StoreThinking (`true`)
- Controls only what is *kept locally*. When `true` (default), `<think>` blocks are stored in
  `chatBody`, persisted chats, exports, and shown in the UI. When `false`, thinking blocks are
  discarded as soon as the response is complete, keeping history compact.

The two options are independent: all four combinations are valid (e.g. `StoreThinking = false`
with `StripThinkingFromAPI = false` means thinking is shown live but kept nowhere).

#### ReasoningEffort (`"medium"`)
- Reasoning configuration for OpenRouter chat and DeepSeek V4 models (DeepSeek API or OpenCode Go). Valid values: `xhigh`, `high`, `medium`, `low`, `minimal`, `none`, `off`. Empty, `none` or `off` disables reasoning.
- For DeepSeek V4 models (OpenCode Go `deepseek-v4.1-flash` / `deepseek-v4-pro`, or the DeepSeek API), gf-lt sends the DeepSeek `thinking` and `reasoning_effort` fields and includes `reasoning_content` on assistant messages. `medium` maps to `high` on models that only expose low/high/max levels. With `StripThinkingFromAPI = false`, `<think>` blocks are moved out of `content` into `reasoning_content` instead of being sent as literal tags.
- The props-table row (`Ctrl+P` → `Reasoning effort`) appears while the current API is OpenRouter, DeepSeek, or OpenCode Go with a DeepSeek model selected.

## Environment Variables

The application supports using environment variables for API keys as fallbacks:

- `OPENROUTER_API_KEY`: Used if `OpenRouterToken` is not set in the config
- `DEEPSEEK_API_KEY`: Used if `DeepSeekToken` is not set in the config
- `OPENCODE_API_KEY`: Used if `OpenCodeGoToken` is not set in the config
