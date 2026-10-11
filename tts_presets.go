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
