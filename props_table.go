package main

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

var _ = sync.RWMutex{}

// Define constants for cell types
const (
	CellTypeCheckbox  = "checkbox"
	CellTypeDropdown  = "dropdown"
	CellTypeInput     = "input"
	CellTypeHeader    = "header"
	CellTypeListPopup = "listpopup"
)

// CellData holds additional data for each cell
type CellData struct {
	Type     string
	Options  []string
	OnChange interface{}
}

// makePropsTable creates a table-based alternative to the props form
// This allows for better key bindings and immediate effect of changes
func makePropsTable(props map[string]float32) *tview.Table {
	// Create a new table
	table := tview.NewTable().
		SetBorders(true).
		SetSelectable(true, false).
		SetSelectedStyle(tcell.StyleDefault.Background(tcell.ColorGray).Foreground(tcell.ColorWhite)) // Allow row selection but not column selection
	// No title: the table's cell borders draw over it. The key bar under the page
	// (see the Ctrl+P handler in tui.go) carries the status and the legend.
	row := 0
	// Add a header or note row
	headerCell := tview.NewTableCell("Props for llamacpp completion call").
		SetTextColor(tcell.ColorYellow).
		SetAlign(tview.AlignLeft).
		SetSelectable(false)
	table.SetCell(row, 0, headerCell)
	table.SetCell(row, 1,
		tview.NewTableCell("press 'x' to exit").
			SetTextColor(tcell.ColorYellow).
			SetSelectable(false))
	row++
	// Store cell data for later use in selection functions
	cellData := make(map[string]*CellData)
	// Helper function to add a checkbox-like row
	addCheckboxRow := func(label string, initialValue bool, onChange func(bool)) {
		table.SetCell(row, 0,
			tview.NewTableCell(label).
				SetTextColor(tcell.ColorWhite).
				SetAlign(tview.AlignLeft).
				SetSelectable(false))
		valueText := "No"
		if initialValue {
			valueText = "Yes"
		}
		valueCell := tview.NewTableCell(valueText).
			SetTextColor(tcell.ColorYellow).
			SetAlign(tview.AlignCenter)
		table.SetCell(row, 1, valueCell)
		// Store cell data
		cellID := fmt.Sprintf("checkbox_%d", row)
		cellData[cellID] = &CellData{
			Type:     CellTypeCheckbox,
			OnChange: onChange,
		}
		row++
	}
	// Helper function to add a dropdown-like row, that opens a list popup
	addListPopupRow := func(label string, options []string, initialValue string, onChange func(string)) {
		table.SetCell(row, 0,
			tview.NewTableCell(label).
				SetTextColor(tcell.ColorWhite).
				SetAlign(tview.AlignLeft).
				SetSelectable(false))
		valueCell := tview.NewTableCell(initialValue).
			SetTextColor(tcell.ColorYellow).
			SetAlign(tview.AlignCenter)
		table.SetCell(row, 1, valueCell)
		// Store cell data
		cellID := fmt.Sprintf("listpopup_%d", row)
		cellData[cellID] = &CellData{
			Type:     CellTypeListPopup,
			Options:  options,
			OnChange: onChange,
		}
		row++
	}
	// Helper function to add a section header row
	addHeaderRow := func(label string) {
		table.SetCell(row, 0,
			tview.NewTableCell(label).
				SetTextColor(tcell.ColorYellow).
				SetAlign(tview.AlignLeft).
				SetSelectable(false))
		table.SetCell(row, 1, tview.NewTableCell(" ").SetSelectable(false))
		row++
	}
	// Helper function to add an input field row
	addInputRow := func(label string, initialValue string, onChange func(string)) {
		table.SetCell(row, 0,
			tview.NewTableCell(label).
				SetTextColor(tcell.ColorWhite).
				SetAlign(tview.AlignLeft).
				SetSelectable(false))
		valueCell := tview.NewTableCell(initialValue).
			SetTextColor(tcell.ColorYellow).
			SetAlign(tview.AlignCenter)
		table.SetCell(row, 1, valueCell)
		// Store cell data
		cellID := fmt.Sprintf("input_%d", row)
		cellData[cellID] = &CellData{
			Type:     CellTypeInput,
			OnChange: onChange,
		}
		row++
	}
	// Add checkboxes
	addCheckboxRow("TTS Enabled", cfg.TTS_ENABLED, func(checked bool) {
		cfg.TTS_ENABLED = checked
	})
	addCheckboxRow("Enable Mouse", cfg.EnableMouse, func(checked bool) {
		cfg.EnableMouse = checked
		// Reconfigure the app's mouse setting
		app.EnableMouse(cfg.EnableMouse)
	})
	addCheckboxRow("Image Preview (file picker)", cfg.ImagePreview, func(checked bool) {
		cfg.ImagePreview = checked
	})
	addCheckboxRow("Allow FS out of root", cfg.FSAllowOutOfRoot, func(checked bool) {
		cfg.FSAllowOutOfRoot = checked
	})
	addCheckboxRow("Auto turn (for cards with many chars)", cfg.AutoTurn, func(checked bool) {
		cfg.AutoTurn = checked
	})
	addCheckboxRow("Char specific context", cfg.CharSpecificContextEnabled, func(checked bool) {
		cfg.CharSpecificContextEnabled = checked
	})
	addCheckboxRow("Disable tool guide", cfg.DisableToolGuide, func(checked bool) {
		cfg.DisableToolGuide = checked
	})
	// Thinking handling: storing in history is independent from sending to the LLM
	addCheckboxRow("Store thinking in history", cfg.ShouldStoreThinking(), func(checked bool) {
		v := checked
		cfg.StoreThinking = &v
	})
	addCheckboxRow("Send thinking to LLM (keep in context)", !cfg.StripThinkingFromAPI, func(checked bool) {
		cfg.StripThinkingFromAPI = !checked
	})
	// Add dropdowns
	logLevels := []string{"Debug", "Info", "Warn"}
	addListPopupRow("Set log level", logLevels, GetLogLevel(), func(option string) {
		setLogLevel(option)
	})
	// Add reasoning effort dropdown (for OpenRouter and supported APIs)
	reasoningEfforts := []string{"", "none", "minimal", "low", "medium", "high", "xhigh"}
	addListPopupRow("Reasoning effort (OR)", reasoningEfforts, cfg.ReasoningEffort, func(option string) {
		cfg.ReasoningEffort = option
	})
	// Automatic date/time markers around conversational messages.
	timestampModes := []string{"Off", "Before", "After"}
	addListPopupRow("Message timestamps", timestampModes, timestampModeLabel(cfg.TimestampMode), func(option string) {
		cfg.TimestampMode = timestampModeFromLabel(option)
	})
	// TTS model presets from [[TTS_PRESETS]]; switching applies immediately.
	if len(cfg.TTSPresets) > 0 {
		addListPopupRow("TTS model", ttsPresetNames(), activeTTSPresetName(), func(option string) {
			applyTTSPreset(option)
		})
	}
	// Helper function to get model list for a given API
	getModelListForAPI := func(api string) []string {
		if strings.Contains(api, "api.deepseek.com/") {
			return []string{"deepseek-chat", "deepseek-reasoner"}
		} else if strings.Contains(api, "openrouter.ai") {
			return ORFreeModels
		} else if isOpenCodeGoAPI(api) {
			refreshOpenCodeGoModelsIfEmpty()
			return OpenCodeGoModels
		}
		// Assume local llama.cpp
		refreshLocalModelsIfEmpty()
		localModelsMu.RLock()
		defer localModelsMu.RUnlock()
		return LocalModels
	}
	// Add input fields
	addInputRow("New char to write msg as", "", func(text string) {
		if text != "" {
			cfg.WriteNextMsgAs = text
		}
	})
	addInputRow("Username", cfg.UserRole, func(text string) {
		if text != "" {
			renameUser(cfg.UserRole, text)
			cfg.UserRole = text
		}
	})
	addInputRow("Timestamp format", cfg.TimestampFormat, func(text string) {
		if text != "" {
			cfg.TimestampFormat = text
		}
	})
	// Proactive mode (proactive.go): she starts the conversation on her own.
	// The ticker re-reads these on every change, so toggling works without a
	// restart. Invalid durations fall back to the defaults (logged).
	addHeaderRow("Proactive (she starts the conversation on her own)")
	addCheckboxRow("Proactive enabled", cfg.Proactive.Enabled, func(checked bool) {
		cfg.Proactive.Enabled = checked
		applyProactiveSettings()
	})
	addListPopupRow("Nudge style", []string{"think", "tool", "user"}, proactiveStyleLabel(), func(option string) {
		cfg.Proactive.Style = option
		applyProactiveSettings()
	})
	addInputRow("Nudge interval (e.g. 10m)", cfg.Proactive.Interval, func(text string) {
		cfg.Proactive.Interval = text
		applyProactiveSettings()
	})
	addInputRow("First nudge after start", cfg.Proactive.FirstAfter, func(text string) {
		cfg.Proactive.FirstAfter = text
		applyProactiveSettings()
	})
	addInputRow("Min quiet time (e.g. 20m)", cfg.Proactive.MinIdle, func(text string) {
		cfg.Proactive.MinIdle = text
		applyProactiveSettings()
	})
	addInputRow("Max nudges per day (0=unlimited)", strconv.Itoa(cfg.Proactive.MaxPerDay), func(text string) {
		if n, err := strconv.Atoi(strings.TrimSpace(text)); err == nil && n >= 0 {
			cfg.Proactive.MaxPerDay = n
		}
		applyProactiveSettings()
	})
	// Add property fields (the float32 values)
	for propName, value := range props {
		propName := propName // capture loop variable for closure
		propValue := fmt.Sprintf("%v", value)
		addInputRow(propName, propValue, func(text string) {
			if val, err := strconv.ParseFloat(text, 32); err == nil {
				props[propName] = float32(val)
			}
		})
	}
	// Set selection function to handle dropdown-like behavior
	table.SetSelectedFunc(func(selectedRow, selectedCol int) {
		// Only handle selection on the value column (column 1)
		if selectedCol != 1 {
			// If user selects the label column, move to the value column
			if table.GetRowCount() > selectedRow && table.GetColumnCount() > 1 {
				table.Select(selectedRow, 1)
			}
			return
		}
		// Get the cell and its corresponding data
		cell := table.GetCell(selectedRow, selectedCol)
		cellID := fmt.Sprintf("checkbox_%d", selectedRow)
		// Check if it's a checkbox
		if cellData[cellID] != nil && cellData[cellID].Type == CellTypeCheckbox {
			data := cellData[cellID]
			if onChange, ok := data.OnChange.(func(bool)); ok {
				// Toggle the checkbox value
				newValue := cell.Text == "No"
				onChange(newValue)
				if newValue {
					cell.SetText("Yes")
				} else {
					cell.SetText("No")
				}
			}
			return
		}
		// Check for dropdown
		dropdownCellID := fmt.Sprintf("dropdown_%d", selectedRow)
		if cellData[dropdownCellID] != nil && cellData[dropdownCellID].Type == CellTypeDropdown {
			data := cellData[dropdownCellID]
			if onChange, ok := data.OnChange.(func(string)); ok && data.Options != nil {
				// Find current option and cycle to next
				currentValue := cell.Text
				currentIndex := -1
				for i, opt := range data.Options {
					if opt == currentValue {
						currentIndex = i
						break
					}
				}
				// Move to next option (cycle back to 0 if at end)
				nextIndex := (currentIndex + 1) % len(data.Options)
				newValue := data.Options[nextIndex]
				onChange(newValue)
				cell.SetText(newValue)
			}
			return
		}
		// Check for listpopup
		listPopupCellID := fmt.Sprintf("listpopup_%d", selectedRow)
		if cellData[listPopupCellID] != nil && cellData[listPopupCellID].Type == CellTypeListPopup {
			data := cellData[listPopupCellID]
			if onChange, ok := data.OnChange.(func(string)); ok {
				// Get label for context
				labelCell := table.GetCell(selectedRow, 0)
				label := "item"
				if labelCell != nil {
					label = labelCell.Text
				}

				// For model selection, always compute fresh options from current API
				if label == "Select a model" {
					freshOptions := getModelListForAPI(cfg.CurrentAPI)
					data.Options = freshOptions
					// Also update the cell data map
					cellData[listPopupCellID].Options = freshOptions
				}

				// Handle nil options
				if data.Options == nil {
					logger.Error("options list is nil for", "label", label)
					showToast("Configuration error", "Options list is nil for "+label)
					return
				}

				// Check for empty options list
				if len(data.Options) == 0 {
					logger.Warn("empty options list for", "label", label, "api", cfg.CurrentAPI, "localModelsLen", len(LocalModels), "orModelsLen", len(ORFreeModels))
					message := "No options available for " + label
					if label == "Select a model" {
						switch {
						case strings.Contains(cfg.CurrentAPI, "openrouter.ai"):
							message = "No OpenRouter models available. Check token and connection."
						case strings.Contains(cfg.CurrentAPI, "api.deepseek.com"):
							message = "DeepSeek models should be available. Please report bug."
						case isOpenCodeGoAPI(cfg.CurrentAPI):
							message = "No OpenCode Go models available. Check token and connection."
						default:
							message = "No llama.cpp models loaded. Ensure llama.cpp server is running with models."
						}
					}
					showToast("Empty list", message)
					return
				}
				// Create a list primitive
				apiList := tview.NewList().ShowSecondaryText(false).
					SetSelectedBackgroundColor(tcell.ColorGray)
				apiList.SetTitle("Select " + label).SetBorder(true)
				for i, api := range data.Options {
					if api == cell.Text {
						apiList.SetCurrentItem(i)
					}
					apiList.AddItem(api, "", 0, nil)
				}
				apiList.SetSelectedFunc(func(index int, mainText string, secondaryText string, shortcut rune) {
					onChange(mainText)
					cell.SetText(mainText)
					pages.RemovePage("apiListPopup")
				})
				apiList.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
					if event.Key() == tcell.KeyEscape {
						pages.RemovePage("apiListPopup")
						return nil
					}
					return event
				})
				modal := func(p tview.Primitive, width, height int) tview.Primitive {
					return tview.NewFlex().
						AddItem(nil, 0, 1, false).
						AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
							AddItem(nil, 0, 1, false).
							AddItem(p, height, 1, true).
							AddItem(nil, 0, 1, false), width, 1, true).
						AddItem(nil, 0, 1, false)
				}
				// Add modal page and make it visible
				pages.AddPage("apiListPopup", modal(apiList, 80, 20), true, true)
				app.SetFocus(apiList)
			}
			return
		}
		// Handle input fields by creating an input modal on selection
		inputCellID := fmt.Sprintf("input_%d", selectedRow)
		if cellData[inputCellID] != nil && cellData[inputCellID].Type == CellTypeInput {
			data := cellData[inputCellID]
			if onChange, ok := data.OnChange.(func(string)); ok {
				// Create an input modal
				currentValue := cell.Text
				inputFld := tview.NewInputField()
				inputFld.SetLabel("Edit value: ")
				inputFld.SetText(currentValue)
				inputFld.SetDoneFunc(func(key tcell.Key) {
					if key == tcell.KeyEnter {
						newText := inputFld.GetText()
						onChange(newText)
						cell.SetText(newText) // Update the table cell
					}
					pages.RemovePage("editModal")
				})
				// Create a simple modal with the input field
				modalFlex := tview.NewFlex().
					SetDirection(tview.FlexRow).
					AddItem(tview.NewBox(), 0, 1, false). // Spacer
					AddItem(tview.NewFlex().
						AddItem(tview.NewBox(), 0, 1, false). // Spacer
						AddItem(inputFld, 30, 1, true).       // Input field
						AddItem(tview.NewBox(), 0, 1, false), // Spacer
										0, 1, true).
					AddItem(tview.NewBox(), 0, 1, false) // Spacer
				// Add modal page and make it visible
				pages.AddPage("editModal", modalFlex, true, true)
			}
			return
		}
	})
	// Set input capture to handle 'x'/Esc for exiting. Esc must work here too:
	// the global bindings now hand Esc to the open page.
	table.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape || (event.Key() == tcell.KeyRune && event.Rune() == 'x') {
			pages.RemovePage(propsPage)
			updateStatusLine()
			return nil
		}
		return event
	})
	return table
}
