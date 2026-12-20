package main

import (
	"fmt"
	"gf-lt/models"
	"sort"
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// Page names for the props table's own popups.
const (
	propsListPopup = "propsListPopup"
	propsEditModal = "propsEditModal"
)

// Row kinds of the props table.
const (
	rowKindHeader = iota
	rowKindCheckbox
	rowKindListPopup
	rowKindInput
)

// propsRow is one line of the props table.
//
// The value is read through a getter, so a rebuild always shows what cfg holds
// right now instead of a stale copy. visible is what makes the table dynamic: a
// row whose parent switch is off is left out entirely (the TTS model picker
// with TTS disabled, the proactive timings with proactive mode off, the
// timestamp layout with timestamps off).
type propsRow struct {
	kind    int
	label   string
	options []string
	value   func() string
	onBool  func(bool)
	onText  func(string)
	visible func() bool // nil = always shown
}

// shown reports whether the row belongs in the table right now.
func (r *propsRow) shown() bool {
	return r.visible == nil || r.visible()
}

// propsTable is the Ctrl+P settings table.
//
// Rows are declared once (propsRows) and the whole table is rebuilt after every
// change, so dependent rows appear and disappear the moment the switch they
// belong to is flipped.
type propsTable struct {
	*tview.Table
	rows []*propsRow
	// rowRefs maps a table row index to its declaration; the header line has
	// no setting behind it, so its entry is nil.
	rowRefs []*propsRow
}

// makePropsTable creates a table-based alternative to the props form
// This allows for better key bindings and immediate effect of changes
func makePropsTable(props map[string]float32) *propsTable {
	pt := &propsTable{
		Table: tview.NewTable().
			SetBorders(true).
			// Allow row selection but not column selection
			SetSelectable(true, false).
			SetSelectedStyle(tcell.StyleDefault.
				Background(tcell.ColorGray).
				Foreground(tcell.ColorWhite)),
		rows: propsRows(props),
	}
	// No title: the table's cell borders draw over it. The key bar under the
	// page (see the Ctrl+P handler in tui.go) carries the status and the
	// legend.
	pt.rebuild("")
	pt.SetSelectedFunc(pt.activate)
	// 'x'/Esc close the page. Esc must work here too: the global bindings now
	// hand Esc to the open page.
	pt.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape || (event.Key() == tcell.KeyRune && event.Rune() == 'x') {
			pages.RemovePage(propsPage)
			updateStatusLine()
			return nil
		}
		return event
	})
	return pt
}

// propsRows declares the table in display order.
//
// To make a row depend on a switch, give it a visible predicate reading the same
// config the switch writes: the rebuild after a toggle then hides or reveals it.
// Rows without one are always shown.
func propsRows(props map[string]float32) []*propsRow {
	propRows := make([]*propsRow, 0, len(props))
	names := make([]string, 0, len(props))
	for name := range props {
		names = append(names, name)
	}
	// The llama.cpp property values (the float32 map). Map order is random, so
	// sorting keeps the rows from jumping around between rebuilds.
	sort.Strings(names)
	for _, name := range names {
		name := name // capture loop variable for the closures
		propRows = append(propRows, &propsRow{
			kind:  rowKindInput,
			label: name,
			value: func() string { return fmt.Sprintf("%v", props[name]) },
			onText: func(text string) {
				if val, err := strconv.ParseFloat(text, 32); err == nil {
					props[name] = float32(val)
				}
			},
		})
	}
	return append(fixedPropsRows(), propRows...)
}

// fixedPropsRows is the hand-written part of the table: the settings gf-lt owns
// itself, in display order.
func fixedPropsRows() []*propsRow {
	return []*propsRow{
		{kind: rowKindCheckbox, label: "TTS Enabled",
			value:  func() string { return yesNo(cfg.TTS_ENABLED) },
			onBool: func(v bool) { cfg.TTS_ENABLED = v }},
		{kind: rowKindCheckbox, label: "Enable Mouse",
			value: func() string { return yesNo(cfg.EnableMouse) },
			onBool: func(v bool) {
				cfg.EnableMouse = v
				// Reconfigure the app's mouse setting
				app.EnableMouse(v)
			}},
		{kind: rowKindCheckbox, label: "Image Preview (file picker)",
			value:  func() string { return yesNo(cfg.ImagePreview) },
			onBool: func(v bool) { cfg.ImagePreview = v }},
		{kind: rowKindCheckbox, label: "Allow FS out of root",
			value:  func() string { return yesNo(cfg.FSAllowOutOfRoot) },
			onBool: func(v bool) { cfg.FSAllowOutOfRoot = v }},
		{kind: rowKindCheckbox, label: "YOLO (allow any tool call)",
			value:  func() string { return yesNo(cfg.YOLO) },
			onBool: func(v bool) { cfg.YOLO = v }},
		{kind: rowKindCheckbox, label: "Auto turn (for cards with many chars)",
			value:  func() string { return yesNo(cfg.AutoTurn) },
			onBool: func(v bool) { cfg.AutoTurn = v }},
		{kind: rowKindCheckbox, label: "Char specific context",
			value:  func() string { return yesNo(cfg.CharSpecificContextEnabled) },
			onBool: func(v bool) { cfg.CharSpecificContextEnabled = v }},
		{kind: rowKindCheckbox, label: "Disable tool guide",
			value:  func() string { return yesNo(cfg.DisableToolGuide) },
			onBool: func(v bool) { cfg.DisableToolGuide = v }},
		// Thinking handling: what is stored in history is independent from what
		// is sent to the LLM, so neither of these hides the other.
		{kind: rowKindCheckbox, label: "Store thinking in history",
			value:  func() string { return yesNo(cfg.ShouldStoreThinking()) },
			onBool: func(v bool) { cfg.StoreThinking = &v }},
		{kind: rowKindCheckbox, label: "Send thinking to LLM (keep in context)",
			value:  func() string { return yesNo(!cfg.StripThinkingFromAPI) },
			onBool: func(v bool) { cfg.StripThinkingFromAPI = !v }},
		{kind: rowKindListPopup, label: "Set log level",
			options: []string{"Debug", "Info", "Warn"},
			value:   GetLogLevel,
			onText:  func(option string) { setLogLevel(option) }},
		// Reasoning effort applies to OpenRouter chat and DeepSeek V4 models
		// (DeepSeek API or OpenCode Go). On other APIs it would be a no-op.
		{kind: rowKindListPopup, label: "Reasoning effort",
			options: []string{"", "none", "off", "minimal", "low", "medium", "high", "xhigh", "max"},
			value:   func() string { return cfg.ReasoningEffort },
			onText:  func(option string) { cfg.ReasoningEffort = option },
			visible: func() bool {
				if strings.Contains(cfg.CurrentAPI, "openrouter.ai") || strings.Contains(cfg.CurrentAPI, "deepseek.com") {
					return true
				}
				return isOpenCodeGoAPI(cfg.CurrentAPI) && chatBody != nil && models.IsDeepSeekModel(chatBody.Model)
			}},
		// Automatic date/time markers around conversational messages.
		{kind: rowKindListPopup, label: "Message timestamps",
			options: []string{"Off", "Before", "After"},
			value:   func() string { return timestampModeLabel(cfg.TimestampMode) },
			onText:  func(option string) { cfg.TimestampMode = timestampModeFromLabel(option) }},
		// TTS model presets from [[TTS_PRESETS]]; switching applies immediately.
		// Without presets there is nothing to pick, and with TTS off the pick
		// changes nothing, so the row shows only when both hold.
		{kind: rowKindListPopup, label: "TTS model",
			options: ttsPresetNames(),
			value:   activeTTSPresetName,
			onText:  func(option string) { applyTTSPreset(option) },
			visible: func() bool { return cfg.TTS_ENABLED && len(cfg.TTSPresets) > 0 }},
		{kind: rowKindInput, label: "New char to write msg as",
			value: func() string { return cfg.WriteNextMsgAs },
			onText: func(text string) {
				if text != "" {
					cfg.WriteNextMsgAs = text
				}
			}},
		{kind: rowKindInput, label: "Username",
			value: func() string { return cfg.UserRole },
			onText: func(text string) {
				if text != "" {
					renameUser(cfg.UserRole, text)
					cfg.UserRole = text
				}
			}},
		// The layout only renders while markers are enabled; with them off the
		// row would edit a value nothing reads.
		{kind: rowKindInput, label: "Timestamp format",
			value: func() string { return cfg.TimestampFormat },
			onText: func(text string) {
				if text != "" {
					cfg.TimestampFormat = text
				}
			},
			visible: func() bool { return timestampMode() != TimestampOff }},
		// Proactive mode (proactive.go): proactive messages from llm. The
		// ticker re-reads these on every change, so toggling works without a
		// restart. Invalid durations fall back to the defaults (logged). The
		// tunings below the switch only matter while it is on.
		{kind: rowKindHeader, label: "Proactive (proactive messages from llm)"},
		{kind: rowKindCheckbox, label: "Proactive enabled",
			value: func() string { return yesNo(cfg.Proactive.Enabled) },
			onBool: func(v bool) {
				cfg.Proactive.Enabled = v
				applyProactiveSettings()
			}},
		{kind: rowKindListPopup, label: "Nudge style",
			options: []string{"think", "tool", "user"},
			value:   proactiveStyleLabel,
			onText: func(option string) {
				cfg.Proactive.Style = option
				applyProactiveSettings()
			},
			visible: proactiveTuningsShown},
		{kind: rowKindInput, label: "Nudge interval (e.g. 10m)",
			value: func() string { return cfg.Proactive.Interval },
			onText: func(text string) {
				cfg.Proactive.Interval = text
				applyProactiveSettings()
			},
			visible: proactiveTuningsShown},
		{kind: rowKindInput, label: "First nudge after start",
			value: func() string { return cfg.Proactive.FirstAfter },
			onText: func(text string) {
				cfg.Proactive.FirstAfter = text
				applyProactiveSettings()
			},
			visible: proactiveTuningsShown},
		{kind: rowKindInput, label: "Min quiet time (e.g. 20m)",
			value: func() string { return cfg.Proactive.MinIdle },
			onText: func(text string) {
				cfg.Proactive.MinIdle = text
				applyProactiveSettings()
			},
			visible: proactiveTuningsShown},
		{kind: rowKindInput, label: "Max nudges per day (0=unlimited)",
			value: func() string { return strconv.Itoa(cfg.Proactive.MaxPerDay) },
			onText: func(text string) {
				if n, err := strconv.Atoi(strings.TrimSpace(text)); err == nil && n >= 0 {
					cfg.Proactive.MaxPerDay = n
				}
				applyProactiveSettings()
			},
			visible: proactiveTuningsShown},
	}
}

// proactiveTuningsShown hides the proactive timings while the mode is off.
func proactiveTuningsShown() bool { return cfg.Proactive.Enabled }

// yesNo renders a checkbox value the way the table shows it.
func yesNo(v bool) string {
	if v {
		return "Yes"
	}
	return "No"
}

// rebuild redraws the table from the declared rows, skipping the ones whose
// parent switch is off, and keeps the cursor on the row labelled keep (empty or
// no longer shown: the first setting).
func (pt *propsTable) rebuild(keep string) {
	pt.Clear()
	pt.rowRefs = make([]*propsRow, 0, len(pt.rows)+1)
	row := 0
	pt.setRowCell(row, 0, "Props for llamacpp completion call", tcell.ColorYellow, tview.AlignLeft, false)
	pt.setRowCell(row, 1, "press 'x' to exit", tcell.ColorYellow, tview.AlignLeft, false)
	pt.rowRefs = append(pt.rowRefs, nil) // the header line is not a setting
	row++
	for _, r := range pt.rows {
		if !r.shown() {
			continue
		}
		if r.kind == rowKindHeader {
			pt.setRowCell(row, 0, r.label, tcell.ColorYellow, tview.AlignLeft, false)
			pt.setRowCell(row, 1, " ", tcell.ColorYellow, tview.AlignLeft, false)
		} else {
			pt.setRowCell(row, 0, r.label, tcell.ColorWhite, tview.AlignLeft, false)
			pt.setRowCell(row, 1, r.value(), tcell.ColorYellow, tview.AlignCenter, true)
		}
		pt.rowRefs = append(pt.rowRefs, r)
		row++
	}
	pt.selectLabel(keep)
}

// setRowCell writes one cell; only the value column is selectable.
func (pt *propsTable) setRowCell(row, col int, text string, color tcell.Color, align int, selectable bool) {
	cell := tview.NewTableCell(text).
		SetTextColor(color).
		SetAlign(align).
		SetSelectable(selectable)
	pt.SetCell(row, col, cell)
}

// selectLabel puts the cursor on the row with the given label, or on the first
// setting when it is missing (a row that just got hidden by its switch).
func (pt *propsTable) selectLabel(label string) {
	target := -1
	for i, r := range pt.rowRefs {
		if r == nil || r.kind == rowKindHeader {
			continue
		}
		if target < 0 {
			target = i
		}
		if r.label == label {
			target = i
			break
		}
	}
	if target < 0 {
		return
	}
	pt.Select(target, 1)
}

// activate runs the row under the cursor: a checkbox flips, a list row opens a
// picker, an input row opens an editor. Every path ends in a rebuild, so rows
// depending on the switch just flipped appear or go away at once.
func (pt *propsTable) activate(row, col int) {
	// Only the value column acts; selecting the label column steps over to it.
	if col != 1 {
		if row >= 0 && row < pt.GetRowCount() {
			pt.Select(row, 1)
		}
		return
	}
	if row < 0 || row >= len(pt.rowRefs) {
		return
	}
	r := pt.rowRefs[row]
	if r == nil {
		return
	}
	switch r.kind {
	case rowKindCheckbox:
		checked := pt.GetCell(row, 1).Text == "Yes"
		if r.onBool != nil {
			r.onBool(!checked)
		}
		pt.rebuild(r.label)
	case rowKindListPopup:
		pt.openListPopup(r, row)
	case rowKindInput:
		pt.openEditor(r)
	}
}

// openListPopup opens the option list of a dropdown-like row.
func (pt *propsTable) openListPopup(r *propsRow, row int) {
	if len(r.options) == 0 {
		logger.Warn("empty options list for", "label", r.label)
		showToast("Empty list", "No options available for "+r.label)
		return
	}
	current := pt.GetCell(row, 1).Text
	list := tview.NewList().ShowSecondaryText(false).
		SetSelectedBackgroundColor(tcell.ColorGray)
	list.SetTitle("Select " + r.label).SetBorder(true)
	for i, option := range r.options {
		if option == current {
			list.SetCurrentItem(i)
		}
		list.AddItem(option, "", 0, nil)
	}
	list.SetSelectedFunc(func(index int, mainText string, secondaryText string, shortcut rune) {
		pages.RemovePage(propsListPopup)
		if r.onText != nil {
			r.onText(mainText)
		}
		pt.rebuild(r.label)
	})
	list.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape {
			pages.RemovePage(propsListPopup)
			return nil
		}
		return event
	})
	pages.AddPage(propsListPopup, modal(list, 80, 20), true, true)
	app.SetFocus(list)
}

// openEditor opens the value of an input row in a modal field.
func (pt *propsTable) openEditor(r *propsRow) {
	inputFld := tview.NewInputField().
		SetLabel("Edit value: ").
		SetText(r.value())
	inputFld.SetDoneFunc(func(key tcell.Key) {
		if key == tcell.KeyEnter && r.onText != nil {
			r.onText(inputFld.GetText())
		}
		pages.RemovePage(propsEditModal)
		pt.rebuild(r.label)
	})
	// A simple modal with the input field, centered like the other popups.
	pages.AddPage(propsEditModal, modal(inputFld, 30, 1), true, true)
}
