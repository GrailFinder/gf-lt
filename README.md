### gf-lt (grail finder's llm tui)
terminal user interface for large language models.
made with use of [tview](https://github.com/rivo/tview)

#### has/supports
- character card spec (load existing cards and [create new ones from the TUI](docs/tutorial_rp.md#creating-a-card-inside-gf-lt));
- API (/chat and /completion): llama.cpp, deepseek, openrouter, opencode go;
- tts/stt (run make commands to get deps);
- image input;
- function calls (function calls are implemented natively, to avoid calling outside sources);
- [character specific context (unique feature)](docs/char-specific-context.md)


#### showcase on youtube
[![gf-lt video showcase](assets/yt_thumb.jpg)](https://youtu.be/WCS4Xc902F8 "gf-lt showcase")

#### feature map
![feature map](docs/featuremap.png)
[interactive/regeneratable source + notes](docs/featuremap.md) · [toolset issues & improvement wishes](docs/tool_issues.md)

#### how it looks
![how it looks](assets/ex01.png)


#### dependencies
- make
- go
- ffmpeg (extra)

#### how to install
(requires golang)
clone the project
```
git clone https://github.com/GrailFinder/gf-lt.git
cd gf-lt
make
```

to run without tts/stt dependencies use
```
make noextra-run
```

#### keybinds
- use `insert` button to paste text from the clipboard to the text area, instead of shift+insert (might freeze the program);
- press f12 for list of keys;
![keybinds](assets/helppage.png)

#### setting up config
```
cp config.example.toml config.toml
```
set values as you need them to be;
[description of config variables](docs/config.md)

the config file is resolved from `-config <path>`, then `$GF_LT_CONFIG`, then
`$XDG_CONFIG_HOME/gf-lt/config.toml` (or `~/.config/gf-lt/config.toml`). the
current directory is not searched, so the installed binary always uses your
home config; `make run` passes the checkout's `config.toml` automatically.

#### setting up STT/TTS services
STT and TTS are separate HTTP servers, configured in `config.toml`; gf-lt is just an
HTTP client for them. See **[docs/audio.md](docs/audio.md)** for the full layout.

- **TTS** — any OpenAI-compatible `/v1/audio/speech` server. Define selectable
  models as `[[TTS_PRESETS]]` in `config.toml`, pick the startup one with
  `TTS_DEFAULT`, and switch at runtime from the props table (**Ctrl+P** →
  `TTS model`). `TTS_URL` is global; each preset carries its own model/voice.
  For `wav` output, an `audio.cpp` audiocpp_server works and the checked-in
  `server.example.json` (copied to the gitignored `server.json` by
  `make start-tts`) serves OmniVoice + PocketTTS on `:8081`.
- **STT** — `Ctrl+R` starts/stops the mic and drops transcripts into the input
  (send with `Esc`). `F11` toggles **live conversation mode**, which sends
  finalized speech automatically and lets you barge in over the bot. Set
  `STT_URL` to any server exposing `POST /v1/audio/transcriptions`; CrispASR in
  `--server` mode is one such server. The `model` field is ignored by such
  servers, so `ASR_MODEL` only matters for backends that validate it.

The `Makefile` starts/stops both local servers for you:

```
make audio-start     # start ASR (:8085) + TTS (:8081)
make audio-status    # what is listening
make audio-stop      # stop both
```
