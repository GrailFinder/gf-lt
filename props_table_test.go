package main

import (
	"io"
	"log/slog"
	"testing"

	"gf-lt/config"
)

// withPropsTestCfg installs a config for the props table tests and restores the
// previous one, plus a discard logger (some row callbacks log through it).
func withPropsTestCfg(t *testing.T, c *config.Config) {
	t.Helper()
	savedCfg, savedLogger := cfg, logger
	cfg = c
	logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	t.Cleanup(func() { cfg, logger = savedCfg, savedLogger })
}

// propsLabelShown reports whether the declared rows would show label.
func propsLabelShown(rows []*propsRow, label string) bool {
	for _, r := range rows {
		if r.label == label && r.shown() {
			return true
		}
	}
	return false
}

// TestPropsRowsHideTTSPicker covers the dependency the Ctrl+P table now
// honours: the model picker is only useful with TTS on and presets configured.
func TestPropsRowsHideTTSPicker(t *testing.T) {
	c := &config.Config{
		TTSPresets: []config.TTSPreset{{Name: "a"}, {Name: "b"}},
	}
	withPropsTestCfg(t, c)

	c.TTS_ENABLED = false
	if propsLabelShown(propsRows(nil), "TTS model") {
		t.Fatal("TTS model row shown while TTS is disabled")
	}
	c.TTS_ENABLED = true
	if !propsLabelShown(propsRows(nil), "TTS model") {
		t.Fatal("TTS model row hidden while TTS is enabled and presets exist")
	}
	// No presets: nothing to pick from, so the row goes away again.
	c.TTSPresets = nil
	if propsLabelShown(propsRows(nil), "TTS model") {
		t.Fatal("TTS model row shown without presets")
	}
}

// TestPropsRowsHideProactiveTunings makes sure the timings follow the switch.
func TestPropsRowsHideProactiveTunings(t *testing.T) {
	c := &config.Config{}
	withPropsTestCfg(t, c)

	tunings := []string{
		"Nudge style",
		"Nudge interval (e.g. 10m)",
		"First nudge after start",
		"Min quiet time (e.g. 20m)",
		"Max nudges per day (0=unlimited)",
	}
	c.Proactive.Enabled = false
	for _, label := range tunings {
		if propsLabelShown(propsRows(nil), label) {
			t.Fatalf("%q shown while proactive mode is off", label)
		}
	}
	// The switch itself and its section header stay reachable.
	if !propsLabelShown(propsRows(nil), "Proactive enabled") {
		t.Fatal("Proactive enabled row must stay visible")
	}
	c.Proactive.Enabled = true
	for _, label := range tunings {
		if !propsLabelShown(propsRows(nil), label) {
			t.Fatalf("%q hidden while proactive mode is on", label)
		}
	}
}

// TestPropsRowsHideTimestampFormat keeps the layout row tied to the mode.
func TestPropsRowsHideTimestampFormat(t *testing.T) {
	c := &config.Config{}
	withPropsTestCfg(t, c)

	for _, mode := range []string{"", TimestampOff, "bogus"} {
		c.TimestampMode = mode
		if propsLabelShown(propsRows(nil), "Timestamp format") {
			t.Fatalf("Timestamp format shown for mode %q", mode)
		}
	}
	for _, mode := range []string{TimestampBefore, TimestampAfter} {
		c.TimestampMode = mode
		if !propsLabelShown(propsRows(nil), "Timestamp format") {
			t.Fatalf("Timestamp format hidden for mode %q", mode)
		}
	}
}

// TestPropsTableToggleRevealsDependentRow drives the real table: flipping the
// TTS switch must add the model row without reopening the page.
func TestPropsTableToggleRevealsDependentRow(t *testing.T) {
	c := &config.Config{TTSPresets: []config.TTSPreset{{Name: "a"}, {Name: "b"}}}
	withPropsTestCfg(t, c)

	table := makePropsTable(nil)
	before := table.GetRowCount()
	ttsRow := table.rowIndexFor("TTS Enabled")
	if ttsRow < 0 {
		t.Fatal("TTS Enabled row missing")
	}
	table.activate(ttsRow, 1) // flips the switch and rebuilds

	if !cfg.TTS_ENABLED {
		t.Fatal("activating the TTS row did not enable TTS")
	}
	if got, want := table.GetRowCount(), before+1; got != want {
		t.Fatalf("row count after enabling TTS = %d, want %d", got, want)
	}
	if table.rowIndexFor("TTS model") < 0 {
		t.Fatal("TTS model row not revealed after enabling TTS")
	}
	// The cursor stays on the switch that was flipped.
	if row, _ := table.GetSelection(); row != table.rowIndexFor("TTS Enabled") {
		t.Fatalf("selection moved to row %d, want the TTS switch", row)
	}

	// Flipping it back hides the row again.
	table.activate(table.rowIndexFor("TTS Enabled"), 1)
	if cfg.TTS_ENABLED {
		t.Fatal("activating the TTS row again did not disable TTS")
	}
	if table.rowIndexFor("TTS model") >= 0 {
		t.Fatal("TTS model row still shown after disabling TTS")
	}
	if got, want := table.GetRowCount(), before; got != want {
		t.Fatalf("row count after disabling TTS = %d, want %d", got, want)
	}
}

// TestPropsTableSelectionFallsBackWhenRowHides covers the cursor of a row that
// disappears under it: it has to land somewhere valid, not on a hidden row.
func TestPropsTableSelectionFallsBackWhenRowHides(t *testing.T) {
	c := &config.Config{Proactive: config.ProactiveConfig{Enabled: false}}
	withPropsTestCfg(t, c)

	table := makePropsTable(nil)
	if table.rowIndexFor("Nudge style") >= 0 {
		t.Fatal("proactive tunings should start hidden")
	}
	if row, col := table.GetSelection(); row < 0 || col != 1 {
		t.Fatalf("selection = (%d,%d), want a value cell", row, col)
	}

	// Enabling proactive reveals the tunings, disabling hides them again while
	// one of them (or a neighbour) may be selected.
	table.activate(table.rowIndexFor("Proactive enabled"), 1)
	styleRow := table.rowIndexFor("Nudge style")
	if styleRow < 0 {
		t.Fatal("Nudge style row not revealed")
	}
	table.Select(styleRow, 1)
	// Disabling hides the row the cursor is on.
	table.activate(table.rowIndexFor("Proactive enabled"), 1)
	if row, col := table.GetSelection(); row < 0 || col != 1 {
		t.Fatalf("selection after hiding = (%d,%d), want a valid value cell", row, col)
	}
	if table.rowIndexFor("Nudge style") >= 0 {
		t.Fatal("Nudge style row still shown after disabling proactive mode")
	}
}

// rowIndexFor returns the table row index of the setting with the given label,
// or -1 when it is not currently shown.
func (pt *propsTable) rowIndexFor(label string) int {
	for i, r := range pt.rowRefs {
		if r == nil || r.label != label {
			continue
		}
		if r.kind == rowKindHeader {
			continue
		}
		return i
	}
	return -1
}

func TestPropsRowsYOLOToggle(t *testing.T) {
	c := &config.Config{}
	withPropsTestCfg(t, c)

	rows := propsRows(nil)
	if !propsLabelShown(rows, "YOLO (allow any tool call)") {
		t.Fatal("YOLO row must be visible")
	}
	for _, r := range rows {
		if r.label != "YOLO (allow any tool call)" {
			continue
		}
		if r.onBool == nil {
			t.Fatal("YOLO row has no toggle")
		}
		r.onBool(true)
		if !c.YOLO {
			t.Fatal("toggling YOLO did not set cfg.YOLO")
		}
		r.onBool(false)
		if c.YOLO {
			t.Fatal("untoggling YOLO did not clear cfg.YOLO")
		}
		return
	}
	t.Fatal("YOLO row not found")
}
