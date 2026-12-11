package main

// TTS preset picker.
//
// config.toml can define several selectable TTS models via [[TTS_PRESETS]] and
// a startup choice via TTS_DEFAULT. The active one is switched at runtime from
// the props table (ctrl+p), which calls applyTTSPreset. The pick lives in
// cfg.TTSActive for the session only; it is not written back to config.toml.

// ttsPresetNames returns the configured preset names, in file order.
func ttsPresetNames() []string {
	names := make([]string, 0, len(cfg.TTSPresets))
	for i := range cfg.TTSPresets {
		names = append(names, cfg.TTSPresets[i].Name)
	}
	return names
}

// activeTTSPresetName returns the name shown for the current selection. Without
// presets it falls back to the configured model id.
func activeTTSPresetName() string {
	if p := cfg.ActiveTTSPreset(); p != nil {
		return p.Name
	}
	return cfg.TTS_MODEL
}

// applyTTSPreset makes the named preset the active one and pushes its voice
// settings into the running orator.
func applyTTSPreset(name string) {
	p := cfg.TTSPresetByName(name)
	if p == nil {
		showToast("tts model", "no such preset: "+name)
		return
	}
	cfg.TTSActive = name
	if orator != nil {
		v := cfg.TTSVoice()
		orator.Configure(v.Model, v.Voice, v.VoiceRef, v.ReferenceText, v.Speed, v.Format)
	} else {
		logger.Warn("tts preset selected before orator was initialized", "preset", name)
	}
	updateStatusLine()
	showToast("tts model", "using "+name)
}

// Signalling helpers for the TTS channels.
//
// The orator reads TTSTextChan/TTSFlushChan/TTSDoneChan from a select, but only
// while it is not inside Speak() - and Speak is a blocking HTTP POST plus audio
// playback. The flush/done channels hold one element, so a plain send parks the
// caller until the orator comes back around. Two of these callers are the tview
// event goroutine (Ctrl+A to shush, Alt+0 to replay) and the chat goroutine that
// finishes a reply: parking either one is what a "frozen TUI" looks like. A
// dropped signal is harmless - the orator is already mid-speech, which is
// exactly the state the signal was asking it to leave.
func signalTTSFlush() {
	select {
	case TTSFlushChan <- true:
	default:
		if logger != nil {
			logger.Debug("tts flush signal dropped, orator is busy")
		}
	}
}

func signalTTSDone() {
	select {
	case TTSDoneChan <- true:
	default:
		if logger != nil {
			logger.Debug("tts stop signal dropped, orator is busy")
		}
	}
}

// ttsTextQueued reports whether a chunk made it into the orator's queue without
// blocking. TTSTextChan is buffered at 10000, so a full queue means the orator
// is stuck somewhere; dropping narration beats freezing the reply.
func ttsTextQueued(chunk string) bool {
	select {
	case TTSTextChan <- chunk:
		return true
	default:
		if logger != nil {
			logger.Debug("tts text queue full, dropping chunk")
		}
		return false
	}
}
