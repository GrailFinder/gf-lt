package main

import (
	"fmt"
	"os"
	"path"
	"strings"

	"gf-lt/models"
	"gf-lt/pngmeta"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

const newCardPage = "newCardPage"

// cardFileName turns a char name into a safe json card file name in SysDir.
func cardFileName(role string) string {
	replacer := strings.NewReplacer(
		" ", "_", "/", "_", "\\", "_", ":", "_", "*", "_",
		"?", "_", "\"", "_", "<", "_", ">", "_", "|", "_",
	)
	// collapse any whitespace (spaces, tabs, newlines) into underscores
	role = strings.Join(strings.Fields(role), "_")
	name := strings.ToLower(replacer.Replace(role))
	name = strings.Trim(name, "_")
	if name == "" {
		name = "new_card"
	}
	return name + ".json"
}

// createCardFile writes a new char card into cfg.SysDir and registers it in the
// in-memory card maps. Text may contain {{char}}/{{user}} placeholders; they are
// kept in the file and substituted when the card is loaded.
func createCardFile(role, sysPrompt, firstMsg string) (*models.CharCard, error) {
	role = strings.TrimSpace(role)
	if role == "" {
		return nil, fmt.Errorf("char name is required")
	}
	if strings.TrimSpace(sysPrompt) == "" {
		return nil, fmt.Errorf("system prompt is required")
	}
	if err := os.MkdirAll(cfg.SysDir, 0o755); err != nil {
		return nil, err
	}
	fpath := path.Join(cfg.SysDir, cardFileName(role))
	if _, err := os.Stat(fpath); err == nil {
		return nil, fmt.Errorf("card already exists: %s", path.Base(fpath))
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	stored := &models.CharCard{
		ID:         models.ComputeCardID(role, fpath),
		Role:       role,
		SysPrompt:  sysPrompt,
		FirstMsg:   firstMsg,
		Characters: []string{role, cfg.UserRole},
		FilePath:   fpath,
	}
	if err := pngmeta.WriteCardJson(stored, fpath); err != nil {
		return nil, err
	}
	// Load it back the same way initSysCards does, so placeholders are
	// substituted and the ID matches what a reload would produce.
	cc, err := pngmeta.ReadCardJson(fpath, cfg.UserRole)
	if err != nil {
		return nil, err
	}
	sysMap[cc.ID] = cc
	roleToID[cc.Role] = cc.ID
	return cc, nil
}

// formKeyCapture handles the shortcuts shared by the new-card form widgets:
// Ctrl+S submits, Esc cancels and Insert is swapped for whatever onInsert
// returns (the text areas use it to turn Insert into a regular Ctrl+V paste).
// Everything else, Tab included, is passed through to the widget.
func formKeyCapture(onSubmit, onCancel func(), onInsert func() *tcell.EventKey) func(*tcell.EventKey) *tcell.EventKey {
	return func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyCtrlS:
			onSubmit()
			return nil
		case tcell.KeyEscape:
			onCancel()
			return nil
		case tcell.KeyInsert:
			return onInsert()
		}
		return event
	}
}

// showNewCardForm shows a modal form for creating a new character card.
func showNewCardForm() {
	roleLabel := "Char name"
	sysLabel := "System prompt"
	firstLabel := "First message (optional)"

	cancel := func() {
		pages.RemovePage(newCardPage)
		if t := pages.GetPage(agentPage); t != nil {
			app.SetFocus(t)
		} else {
			app.SetFocus(textArea)
		}
	}

	// declared before the closure below so the closure can reference the form
	var form *tview.Form
	createCard := func() {
		role := form.GetFormItemByLabel(roleLabel).(*tview.InputField).GetText()
		sysPrompt := form.GetFormItemByLabel(sysLabel).(*tview.TextArea).GetText()
		firstMsg := form.GetFormItemByLabel(firstLabel).(*tview.TextArea).GetText()

		cc, err := createCardFile(role, sysPrompt, firstMsg)
		if err != nil {
			logger.Warn("failed to create card", "error", err)
			showToast("error", err.Error())
			return
		}
		applyCharCard(cc, false)
		textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
		colorText()
		updateStatusLine()
		pages.RemovePage(newCardPage)
		pages.RemovePage(agentPage)
		app.SetFocus(textArea)
		showToast("card created", cc.Role)
	}

	form = tview.NewForm().
		AddInputField(roleLabel, "", 40, nil, nil).
		AddTextArea(sysLabel, "", 0, 8, 0, nil).
		AddTextArea(firstLabel, "", 0, 5, 0, nil).
		AddButton("create", createCard).
		AddButton("cancel", cancel)
	form.SetBorder(true)
	form.SetTitle(" create new card — Tab: next | Ctrl+S: create | Esc: cancel ")
	form.SetCancelFunc(cancel)
	form.GetFormItemByLabel(sysLabel).(*tview.TextArea).
		SetPlaceholder("System prompt / character description...")
	form.GetFormItemByLabel(firstLabel).(*tview.TextArea).
		SetPlaceholder("Optional first message the character sends...")

	// Ctrl+S submits, Esc cancels and Insert pastes from the system clipboard
	// from any focused item. Tab is left to the form, which moves focus to the
	// next field (the form sets its own finished handler on every item). The
	// form itself never receives keys, so the capture has to be attached to
	// each item.
	makeCapture := func(onInsert func() *tcell.EventKey) func(*tcell.EventKey) *tcell.EventKey {
		return formKeyCapture(createCard, cancel, onInsert)
	}
	// Text areas paste at the cursor: give them the OS clipboard and turn
	// Insert into their regular Ctrl+V paste.
	attachToTextArea := func(area *tview.TextArea) {
		area.SetClipboard(nil, func() string {
			text, err := readFromClipboard()
			if err != nil {
				logger.Warn("failed to read clipboard", "error", err)
				showToast("clipboard", err.Error())
				return ""
			}
			return text
		})
		area.SetInputCapture(makeCapture(func() *tcell.EventKey {
			return tcell.NewEventKey(tcell.KeyCtrlV, 0, tcell.ModNone)
		}))
	}
	for i := 0; i < form.GetFormItemCount(); i++ {
		switch item := form.GetFormItem(i).(type) {
		case *tview.InputField:
			item.SetInputCapture(makeCapture(func() *tcell.EventKey {
				text, err := readFromClipboard()
				if err != nil {
					logger.Warn("failed to read clipboard", "error", err)
					showToast("clipboard", err.Error())
					return nil
				}
				// Input fields are single line; drop pasted line breaks.
				text = strings.ReplaceAll(strings.ReplaceAll(text, "\r", ""), "\n", " ")
				item.SetText(item.GetText() + text)
				return nil
			}))
		case *tview.TextArea:
			attachToTextArea(item)
		}
	}
	buttonCapture := makeCapture(func() *tcell.EventKey { return nil })
	for i := 0; i < form.GetButtonCount(); i++ {
		form.GetButton(i).SetInputCapture(buttonCapture)
	}

	modal := tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(form, 26, 3, true).
			AddItem(nil, 0, 1, false), 100, 1, true).
		AddItem(nil, 0, 1, false)
	pages.AddPage(newCardPage, modal, true, true)
	app.SetFocus(form.GetFormItem(0))
}
