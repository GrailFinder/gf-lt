# Audio: TTS & STT

gf-lt does not synthesize or transcribe audio itself. It is an HTTP client for
two independent local servers:

```
                 gf-lt                                   servers
  ┌───────────────────────────────┐        ┌────────────────────────────────────┐
  │ TTS  ──► POST /v1/audio/speech ──────► │ audio.cpp audiocpp_server  (:8081) │
  │ STT  ──► POST /v1/audio/trans... ────► │ crispasr --server          (:8085) │
  └───────────────────────────────┘        └────────────────────────────────────┘
```

Both are optional. Build without them using `make noextra-run`; the `extra`
build (`make build`, the default) contains the client code.

Ports and paths below are the defaults used by `config.example.toml`, the
checked-in `server.example.json` and the `Makefile`. They are all overridable.

## Starting the servers

The `Makefile` can start/stop both servers in the background (pidfiles and logs
live in `.run/`, which is gitignored):

| Command | Effect |
|---|---|
| `make start-tts` / `make stop-tts` | audio.cpp TTS server (`TTSPort`, default 8081) |
| `make start-asr` / `make stop-asr` | CrispASR server (`ASRPort`, default 8085) |
| `make audio-start` / `make audio-stop` | both |
| `make audio-restart` | restart both (needed after editing `server.json`) |
| `make audio-status` | what is listening on both ports |
| `make tts-models` | models the TTS server is serving |
| `make tts-loaded` | which TTS models are resident in VRAM |
| `make tts-unload` | unload all TTS models (`MODEL=<id>` for one) |

Relevant variables (override on the command line):

```make
CrispASRDir     ?= /mnt/nvme/llms/CrispASR
CrispASRModel   ?= $(CrispASRDir)/models/parakeet-primeline-q8_0.gguf
CrispASRBackend ?= parakeet
ASRHost / ASRPort
AudioCppServer  ?= /mnt/nvme/projects_heavy/ttss/audio.cpp/build/linux-cuda-release/bin/audiocpp_server
AudioCppSpecs   ?= /mnt/nvme/projects_heavy/ttss/audio.cpp/model_specs
AudioCppConfig  ?= server.json
TTSPort         ?= 8081
RunDir          ?= .run
```

`stop-*` kills the pidfile process and then any remaining listener on the port,
so it also handles servers started by hand (and audio.cpp's worker child).

## TTS

### Providers

`TTS_PROVIDER` selects the client implementation:

- `"openai"` / `"kokoro"` / `"audiocpp"` — any OpenAI-compatible
  `POST /v1/audio/speech` server (`TTS_URL`). This is the path for audio.cpp.
- `"google"` — Google Translate TTS, played locally; supports only speed and
  language, ignores model/voice.

### Presets (recommended)

Instead of editing `TTS_MODEL`/`TTS_VOICE`/... every time, define a list in
`config.toml` and switch at runtime from the props table (**Ctrl+P** → `TTS
model`):

```toml
TTS_URL = "http://localhost:8081/v1/audio/speech"
TTS_PROVIDER = "openai"
TTS_DEFAULT = "omnivoice"        # startup choice; empty = first preset

[[TTS_PRESETS]]
Name = "omnivoice"
Model = "omnivoice"
Voice = "nessi_sample"           # used only when VoiceRef is empty
VoiceRef = "/path/to/reference.wav"          # server-side path (cloning)
ReferenceText = "transcript of the reference audio"
Speed = 1.1
Format = "wav"

[[TTS_PRESETS]]
Name = "pocket-tts"
Model = "pocket-tts"
Voice = "azelma"
VoiceRef = ""
ReferenceText = ""
Speed = 1.2
Format = "wav"
```

- **When at least one preset exists, the preset list replaces the flat
  `TTS_MODEL` / `TTS_VOICE` / `TTS_VOICE_REF` / `TTS_REFERENCE_TEXT` /
  `TTS_SPEED` / `TTS_FORMAT` keys.** With no presets, those flat keys still work
  exactly as before.
- `TTS_URL`, `TTS_PROVIDER`, `TTS_ENABLED`, `TTS_LANGUAGE` are always global.
- Picking a preset calls `Orator.Configure(...)` — no restart. The pick is
  **session-only**; `TTS_DEFAULT` is not rewritten.
- The active preset is shown in the status line: `| tts: omnivoice (ctrl+p)`.
- **TOML caveat:** `[[TTS_PRESETS]]` is an array-of-tables, so put the blocks at
  the **end** of `config.toml`. Any top-level key placed after them would be
  parsed as a field of the last preset.

### Cloning vs preset voice

If a preset's `VoiceRef` is set, gf-lt sends `voice_ref` (and
`reference_text` when present) and **omits `voice`**, so the server cannot
prefer a stale preset. OmniVoice requires `ReferenceText` for a clone — it
returns HTTP 500 otherwise. For a plain preset voice, leave `VoiceRef` empty.

### Speed

`Speed` is only sent when > 0. Some backends reject optional runtime controls:
audio.cpp's PocketTTS answers `500 does not support runtime style controls` when
`speed` is present. gf-lt never sends `speed` to PocketTTS, and for any other
model it drops `speed`, caches that fact and retries once, so a per-model
limitation does not fail every sentence. See `extra/openai_tts.go`.

### Format

`Format` (or `TTS_FORMAT`) is the `response_format`. audio.cpp only encodes
WAV; anything else can silently return a 44-byte empty file. Default is `wav`.

### audio.cpp `server.json`

`server.example.json` is a tracked template; the real `server.json` is
**gitignored** because it holds machine-specific absolute model paths.
`make start-tts` copies the example to `server.json` on first run, then reads
that. It is a multi-model config on port 8081 with lazy loading:

```json
{
  "host": "127.0.0.1", "port": 8081,
  "lazy_load": true,
  "max_loaded_models": 1,
  "models": [
    { "id": "omnivoice",  "family": "omnivoice",  "path": ".../models/OmniVoice", "task": "tts", "mode": "offline" },
    { "id": "pocket-tts", "family": "pocket_tts", "path": ".../models/pocket-tts", "task": "tts", "mode": "offline",
      "load_options": {"language": "english"}, "session_options": {"language": "english"} }
  ]
}
```

`id` must match the preset's `Model`. `max_loaded_models: 1` evicts the idle
other model when you switch, bounding VRAM. Edit `server.json` (not the
example) and run `make audio-restart` to apply changes.

### Freeing VRAM

audio.cpp can unload models at runtime without a restart:

- `POST /v1/tasks/unload_models` with `{"model_ids": ["pocket-tts"]}`
- `POST /v1/tasks/unload_all_models` (no body)

Both wait for in-flight inference, then free device memory; the next request
reloads lazily. Wrapped as `make tts-unload [MODEL=...]`. Automatic options:

- `max_loaded_models` — evict the LRU idle model when a new one loads.
- `idle_unload_ms` — unload everything after N ms without use (off by default).
- `--ui-management` (needs an `AUDIOCPP_BUILD_NATIVE_MODEL_MANAGER=ON` build)
  enables the WebUI model manager endpoints.

## STT

### Backend

`STT_TYPE = "OPENAI_COMPAT"` (aliases `openai_compat`, `crispasr`) posts to
`{STT_URL}/v1/audio/transcriptions`. `STT_URL` is the bare host:port. Any such
server works; `crispasr --server` is what the Makefile runs. Such servers load
their own model, so `ASR_MODEL` (the multipart `model` field) is usually ignored.

Capture is done with `ffmpeg` from ALSA `default` at `STT_SR`, using a simple
level VAD: an adaptive noise floor with `threshold = max(noiseFloor * 2.5, 300)`.

```toml
STT_ENABLED = true
STT_URL = "http://localhost:8085"
STT_SR = 16000
STT_SILENCE_MS = 1000      # silence before a segment is finalized
STT_MIN_SPEECH_MS = 200    # shorter bursts are dropped as noise
STT_LIVE_MODE = false      # start in live conversation mode
```

### Dictation mode — `Ctrl+R`

Press `Ctrl+R` to start the mic, speak, press `Ctrl+R` again to stop. Each
silence-delimited segment is transcribed asynchronously and appended to the
input area. **Sending is still `Esc`** — this is deliberate: dictation writes
into the same buffer as typing, and `Esc` is the one submit key.

### Live conversation mode — `F11`

`F11` (or `STT_LIVE_MODE = true` at startup) turns finalized speech into a sent
message automatically — no `Esc`:

- Each finalized utterance is filtered (filler words, very short transcripts,
  duplicates), echoed to the chat view, and queued as a normal user turn.
- Speaking while the bot is thinking **or still speaking TTS** barges in: the
  LLM stream is aborted, TTS playback is cut, and the new utterance starts the
  next turn. The "still speaking" part uses an orator-reported `TTSIsBusy()`,
  because a chat round ends before its TTS finishes playing.
- **Tool use is disabled while live mode is active** (a tool round can run for
  minutes, which makes turn-taking meaningless). The previous setting is
  restored when live mode is turned off.
- The status line shows `LIVE (F11)`.
- **Use headphones.** The mic hears whatever the speakers play, so without them
  the bot's own TTS will trigger barge-in against itself.

Barge-in is driven by VAD *finals*, so it reacts after the `STT_SILENCE_MS`
gap. Partial-based (instant) barge-in would need a streaming ASR backend.

### Tuning

- `STT_SILENCE_MS` — lower = snappier turns but more mid-sentence splits;
  higher = fewer fragments but laggier live mode.
- `STT_MIN_SPEECH_MS` — raise to reject more noise (default 200 ms).

## Config reference

| Key | Default | Notes |
|---|---|---|
| `TTS_ENABLED` | `false` | master switch |
| `TTS_PROVIDER` | `"openai"` | `openai`/`kokoro`/`audiocpp` \| `google` |
| `TTS_URL` | `"http://localhost:8880/v1/audio/speech"` | |
| `TTS_PRESETS` | `[]` | `[[TTS_PRESETS]]` array; see above |
| `TTS_DEFAULT` | `""` | startup preset; empty = first |
| `TTS_MODEL`, `TTS_VOICE`, `TTS_VOICE_REF`, `TTS_REFERENCE_TEXT`, `TTS_SPEED`, `TTS_FORMAT` | — | used only when no presets are defined |
| `TTS_LANGUAGE` | `"en"` | `google` provider |
| `STT_ENABLED` | `false` | master switch |
| `STT_TYPE` | `"OPENAI_COMPAT"` | aliases `openai_compat`, `crispasr` |
| `STT_URL` | `"http://localhost:8085"` | bare host:port |
| `STT_SR` | `16000` | mic sample rate |
| `STT_SILENCE_MS` | `1000` | segment finalize silence |
| `STT_MIN_SPEECH_MS` | `200` | minimum accepted speech burst |
| `STT_LIVE_MODE` | `false` | start in live conversation mode (F11) |

## Troubleshooting

- **`500 ... does not support runtime style controls`** — the model rejects
  `speed`. gf-lt omits `speed` for PocketTTS and auto-retries without it for
  other models. If you still see many of these, you are on an older build.
- **Empty/44-byte audio** — the server was asked for a non-WAV format. Keep
  `Format`/`TTS_FORMAT = "wav"` for audio.cpp.
- **`404` / unknown model** — the preset's `Model` does not match an `id` in
  `server.json`; check `make tts-models`, then `make audio-restart` after edits.
- **Bot interrupts itself in live mode** — headphones, or leave live mode.
- **`voice_ref` sent to a preset voice** — clear `VoiceRef` in the preset.
