package main

import (
	"fmt"
	"gf-lt/models"
	"path"
	"slices"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// showModelSelectionPopup creates a modal popup to select a model
func showModelSelectionPopup() {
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
		// Assume local llama.cpp - fetch with load status
		models, err := fetchLCPModelsWithLoadStatus()
		if err != nil {
			logger.Error("failed to fetch models with load status", "error", err)
			return LocalModels
		}
		return models
	}
	// Get the current model list based on the API
	modelList := getModelListForAPI(cfg.CurrentAPI)
	// Check for empty options list
	if len(modelList) == 0 {
		logger.Warn("empty model list for", "api", cfg.CurrentAPI, "localModelsLen", len(LocalModels), "orModelsLen", len(ORFreeModels))
		var message string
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
		showToast("Empty list", message)
		return
	}
	// Create a list primitive
	modelListWidget := tview.NewList().ShowSecondaryText(false).
		SetSelectedBackgroundColor(tcell.ColorGray)
	modelListWidget.SetTitle("Select Model").SetBorder(true)
	// Find the current model index to set as selected
	currentModelIndex := -1
	for i, model := range modelList {
		if strings.TrimPrefix(model, models.LoadedMark) == chatBody.Model {
			currentModelIndex = i
		}
		modelListWidget.AddItem(model, "", 0, nil)
	}
	// Set the current selection if found
	if currentModelIndex != -1 {
		modelListWidget.SetCurrentItem(currentModelIndex)
	}
	modelListWidget.SetSelectedFunc(func(index int, mainText string, secondaryText string, shortcut rune) {
		modelName := strings.TrimPrefix(mainText, models.LoadedMark)
		chatBody.Model = modelName
		cfg.CurrentModel = chatBody.Model
		fetchMediaMarker()
		pages.RemovePage("modelSelectionPopup")
		app.SetFocus(textArea)
		updateCachedModelColor()
		updateStatusLine()
	})
	modelListWidget.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape {
			pages.RemovePage("modelSelectionPopup")
			app.SetFocus(textArea)
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'x' {
			pages.RemovePage("modelSelectionPopup")
			app.SetFocus(textArea)
			return nil
		}
		return event
	})
	// Add modal page and make it visible
	pages.AddPage("modelSelectionPopup", modal(modelListWidget, 80, 20), true, true)
	app.SetFocus(modelListWidget)
}

// showAPILinkSelectionPopup creates a modal popup to select an API link
func showAPILinkSelectionPopup() {
	// Prepare API links dropdown - ensure current API is in the list, avoid duplicates
	apiLinks := make([]string, 0, len(cfg.ApiLinks)+1)
	// Add current API first if it's not already in ApiLinks
	foundCurrentAPI := false
	for _, api := range cfg.ApiLinks {
		if api == cfg.CurrentAPI {
			foundCurrentAPI = true
		}
		apiLinks = append(apiLinks, api)
	}
	// If current API is not in the list, add it at the beginning
	if !foundCurrentAPI {
		apiLinks = make([]string, 0, len(cfg.ApiLinks)+1)
		apiLinks = append(apiLinks, cfg.CurrentAPI)
		apiLinks = append(apiLinks, cfg.ApiLinks...)
	}
	// Check for empty options list
	if len(apiLinks) == 0 {
		logger.Warn("no API links available for selection")
		message := "No API links available. Please configure API links in your config file."
		showToast("Empty list", message)
		return
	}
	// Create a list primitive
	apiListWidget := tview.NewList().ShowSecondaryText(false).
		SetSelectedBackgroundColor(tcell.ColorGray)
	apiListWidget.SetTitle("Select API Link").SetBorder(true)
	// Find the current API index to set as selected
	currentAPIIndex := -1
	for i, api := range apiLinks {
		if api == cfg.CurrentAPI {
			currentAPIIndex = i
		}
		apiListWidget.AddItem(api, "", 0, nil)
	}
	// Set the current selection if found
	if currentAPIIndex != -1 {
		apiListWidget.SetCurrentItem(currentAPIIndex)
	}
	apiListWidget.SetSelectedFunc(func(index int, mainText string, secondaryText string, shortcut rune) {
		// Update the API in config
		cfg.CurrentAPI = mainText
		// tools.UpdateToolCapabilities()
		// Update model list based on new API
		// Helper function to get model list for a given API (same as in props_table.go)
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
		newModelList := getModelListForAPI(cfg.CurrentAPI)
		// Ensure chatBody.Model is in the new list; if not, set to first available model
		if len(newModelList) > 0 && !slices.Contains(newModelList, chatBody.Model) {
			chatBody.Model = strings.TrimPrefix(newModelList[0], models.LoadedMark)
			cfg.CurrentModel = chatBody.Model
			UpdateToolCapabilities()
		}
		pages.RemovePage("apiLinkSelectionPopup")
		app.SetFocus(textArea)
		choseChunkParser()
		updateCachedModelColor()
		updateStatusLine()
	})
	apiListWidget.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape {
			pages.RemovePage("apiLinkSelectionPopup")
			app.SetFocus(textArea)
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'x' {
			pages.RemovePage("apiLinkSelectionPopup")
			app.SetFocus(textArea)
			return nil
		}
		return event
	})
	// Add modal page and make it visible
	pages.AddPage("apiLinkSelectionPopup", modal(apiListWidget, 80, 20), true, true)
	app.SetFocus(apiListWidget)
}

// showUserRoleSelectionPopup creates a modal popup to select a user role
func showUserRoleSelectionPopup() {
	// Get the list of available roles
	roles := listRolesWithUser()
	// Check for empty options list
	if len(roles) == 0 {
		logger.Warn("no roles available for selection")
		message := "No roles available for selection."
		showToast("Empty list", message)
		return
	}
	// Create a list primitive
	roleListWidget := tview.NewList().ShowSecondaryText(false).
		SetSelectedBackgroundColor(tcell.ColorGray)
	roleListWidget.SetTitle("Select User Role").SetBorder(true)
	// Find the current role index to set as selected
	currentRole := cfg.UserRole
	if cfg.WriteNextMsgAs != "" {
		currentRole = cfg.WriteNextMsgAs
	}
	currentRoleIndex := -1
	for i, role := range roles {
		if strings.EqualFold(role, currentRole) {
			currentRoleIndex = i
		}
		roleListWidget.AddItem(role, "", 0, nil)
	}
	// Set the current selection if found
	if currentRoleIndex != -1 {
		roleListWidget.SetCurrentItem(currentRoleIndex)
	}
	roleListWidget.SetSelectedFunc(func(index int, mainText string, secondaryText string, shortcut rune) {
		// Update the user role in config
		cfg.WriteNextMsgAs = mainText
		// role got switch, update textview with character specific context for user
		filtered := filterMessagesForCharacter(chatBody.Messages, mainText)
		textView.SetText(chatToText(filtered, cfg.ShowSys))
		// Remove the popup page
		pages.RemovePage("userRoleSelectionPopup")
		app.SetFocus(textArea)
		// Update the status line to reflect the change
		updateStatusLine()
		colorText()
	})
	roleListWidget.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape {
			pages.RemovePage("userRoleSelectionPopup")
			app.SetFocus(textArea)
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'x' {
			pages.RemovePage("userRoleSelectionPopup")
			app.SetFocus(textArea)
			return nil
		}
		return event
	})
	// Add modal page and make it visible
	pages.AddPage("userRoleSelectionPopup", modal(roleListWidget, 80, 20), true, true)
	app.SetFocus(roleListWidget)
}

// showBotRoleSelectionPopup creates a modal popup to select a bot role
func showBotRoleSelectionPopup() {
	// Get the list of available roles
	roles := listChatRoles()
	if len(roles) == 0 {
		logger.Warn("empty roles in chat")
	}
	if !strInSlice(cfg.AssistantRole, roles) {
		roles = append(roles, cfg.AssistantRole)
	}
	// Check for empty options list
	if len(roles) == 0 {
		logger.Warn("no roles available for selection")
		message := "No roles available for selection."
		showToast("Empty list", message)
		return
	}
	// Create a list primitive
	roleListWidget := tview.NewList().ShowSecondaryText(false).
		SetSelectedBackgroundColor(tcell.ColorGray)
	roleListWidget.SetTitle("Select Bot Role").SetBorder(true)
	// Find the current role index to set as selected
	currentRole := cfg.AssistantRole
	if cfg.WriteNextMsgAsCompletionAgent != "" {
		currentRole = cfg.WriteNextMsgAsCompletionAgent
	}
	currentRoleIndex := -1
	for i, role := range roles {
		if strings.EqualFold(role, currentRole) {
			currentRoleIndex = i
		}
		roleListWidget.AddItem(role, "", 0, nil)
	}
	// Set the current selection if found
	if currentRoleIndex != -1 {
		roleListWidget.SetCurrentItem(currentRoleIndex)
	}
	roleListWidget.SetSelectedFunc(func(index int, mainText string, secondaryText string, shortcut rune) {
		// Update the bot role in config
		cfg.WriteNextMsgAsCompletionAgent = mainText
		// Remove the popup page
		pages.RemovePage("botRoleSelectionPopup")
		app.SetFocus(textArea)
		// Update the status line to reflect the change
		updateStatusLine()
	})
	roleListWidget.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape {
			pages.RemovePage("botRoleSelectionPopup")
			app.SetFocus(textArea)
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'x' {
			pages.RemovePage("botRoleSelectionPopup")
			app.SetFocus(textArea)
			return nil
		}
		return event
	})
	// Add modal page and make it visible
	pages.AddPage("botRoleSelectionPopup", modal(roleListWidget, 80, 20), true, true)
	app.SetFocus(roleListWidget)
}

// completionTarget is the widget a file completion is applied to. Each input
// widget differs only in how the current text and cursor are read and how the
// completed text is written back, so that is all this hides.
type completionTarget struct {
	// name is used to build the popup's page name, so the two inputs can have
	// a popup open at the same time without clobbering each other.
	name string
	// read returns the current text and the cursor's byte offset in it.
	read func() (text string, cursor int)
	// write replaces the text with the completed one.
	write func(text string)
	// refocus puts focus back where it was when the popup closes.
	refocus func()
}

// textAreaTarget completes into the chat input box. The tview TextArea records
// the cursor as a selection, so GetSelection reports the byte offset; with no
// selection its start and end are both the cursor.
func textAreaTarget() completionTarget {
	return completionTarget{
		name: "textAreaFileCompletion",
		read: func() (string, int) {
			text := textArea.GetText()
			_, _, end := textArea.GetSelection()
			return text, min(end, len(text))
		},
		write: func(text string) {
			textArea.Replace(0, textArea.GetTextLength(), text)
		},
		refocus: func() { app.SetFocus(textArea) },
	}
}

// shellInputTarget completes into the shell prompt. InputField exposes no
// cursor position, so completion there happens at the end of the line.
func shellInputTarget() completionTarget {
	return completionTarget{
		name: "shellFileCompletion",
		read: func() (string, int) {
			text := shellInput.GetText()
			return text, len(text)
		},
		write:   func(text string) { shellInput.SetText(text) },
		refocus: func() { app.SetFocus(shellInput) },
	}
}

// showFileCompletion offers the files matching the "@..." token at the cursor
// in the target widget's text.
//
// A single match is inserted straight away: a popup you have to confirm with a
// key is noise when there is nothing to choose. Otherwise the matches are shown
// in a list, with the containing directory as the secondary text so two entries
// with the same basename can still be told apart.
func showFileCompletion(baseDir string, t completionTarget) {
	text, cursor := t.read()
	_, filter, ok := completionFilter(text, cursor)
	if !ok {
		return
	}
	if baseDir == "" {
		baseDir = "."
	}
	matches := scanFiles(baseDir, filter)
	if len(matches) == 0 {
		return
	}
	// Re-read the widget when the choice is accepted rather than reusing the
	// snapshot taken when the popup opened: the text can change in between.
	apply := func(c fileCompletion) {
		curText, curCursor := t.read()
		newText, _ := applyCompletion(curText, curCursor, c)
		t.write(newText)
	}
	if len(matches) == 1 {
		apply(matches[0])
		return
	}
	if pages == nil || app == nil {
		// No TUI to show a list in (unit tests, CLI mode): take the best match
		// rather than dropping the completion on the floor.
		apply(matches[0])
		return
	}
	pageName := t.name + "Popup"
	// What was typed is shown in the title so the list reads as a filter over
	// the typed token rather than as an unrelated menu.
	widget := tview.NewList().
		SetSecondaryTextColor(tcell.ColorGray).
		SetSelectedBackgroundColor(tcell.ColorGray)
	widget.SetTitle(fmt.Sprintf("file completion (@%s)", filter)).SetBorder(true)
	for _, c := range matches {
		// The name is what distinguishes entries at a glance; the directory
		// disambiguates the same name in two folders, so only show it when
		// there is one.
		label := path.Base(c.Path)
		if c.Dir {
			label += "/"
		}
		dir := path.Dir(c.Path)
		if dir == "." {
			dir = ""
		}
		widget.AddItem(label, dir, 0, nil)
	}
	widget.SetSelectedFunc(func(index int, mainText, secondaryText string, shortcut rune) {
		if index < 0 || index >= len(matches) {
			return
		}
		apply(matches[index])
		pages.RemovePage(pageName)
		t.refocus()
	})
	widget.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape ||
			(event.Key() == tcell.KeyRune && event.Rune() == 'x') {
			pages.RemovePage(pageName)
			t.refocus()
			return nil
		}
		return event
	})
	// Each entry takes two rows: its name, then the directory it is in. Grow
	// the box to fit the entries so a handful of matches is not lost in a
	// 20-row frame, plus the two border rows, capped to what fits on screen.
	height := min(2*len(matches)+2, 20)
	pages.AddPage(pageName, modal(widget, 60, height), true, true)
	app.SetFocus(widget)
}

// showShellFileCompletionPopup completes a path reference in the shell prompt.
func showShellFileCompletionPopup() {
	baseDir := shellDir
	if baseDir == "" {
		baseDir = cfg.FilePickerDir
	}
	showFileCompletion(baseDir, shellInputTarget())
}

// showTextAreaFileCompletionPopup completes a path reference in the chat input.
func showTextAreaFileCompletionPopup() {
	showFileCompletion(cfg.FilePickerDir, textAreaTarget())
}

func updateWidgetColors(theme *tview.Theme) {
	bgColor := theme.PrimitiveBackgroundColor
	fgColor := theme.PrimaryTextColor
	borderColor := theme.BorderColor
	titleColor := theme.TitleColor
	textView.SetBackgroundColor(bgColor)
	textView.SetTextColor(fgColor)
	textView.SetBorderColor(borderColor)
	textView.SetTitleColor(titleColor)
	textArea.SetBackgroundColor(bgColor)
	textArea.SetBorderColor(borderColor)
	textArea.SetTitleColor(titleColor)
	textArea.SetTextStyle(tcell.StyleDefault.Background(bgColor).Foreground(fgColor))
	textArea.SetPlaceholderStyle(tcell.StyleDefault.Background(bgColor).Foreground(fgColor))
	textArea.SetText(textArea.GetText(), true)
	editArea.SetBackgroundColor(bgColor)
	editArea.SetBorderColor(borderColor)
	editArea.SetTitleColor(titleColor)
	editArea.SetTextStyle(tcell.StyleDefault.Background(bgColor).Foreground(fgColor))
	editArea.SetPlaceholderStyle(tcell.StyleDefault.Background(bgColor).Foreground(fgColor))
	editArea.SetText(editArea.GetText(), true)
	statusLineWidget.SetBackgroundColor(bgColor)
	statusLineWidget.SetTextColor(fgColor)
	statusLineWidget.SetBorderColor(borderColor)
	statusLineWidget.SetTitleColor(titleColor)
	helpView.SetBackgroundColor(bgColor)
	helpView.SetTextColor(fgColor)
	helpView.SetBorderColor(borderColor)
	helpView.SetTitleColor(titleColor)
	searchField.SetBackgroundColor(bgColor)
	searchField.SetBorderColor(borderColor)
	searchField.SetTitleColor(titleColor)
}

// showColorschemeSelectionPopup creates a modal popup to select a colorscheme
func showColorschemeSelectionPopup() {
	// Get the list of available colorschemes
	schemeNames := make([]string, 0, len(colorschemes))
	for name := range colorschemes {
		schemeNames = append(schemeNames, name)
	}
	slices.Sort(schemeNames)
	// Check for empty options list
	if len(schemeNames) == 0 {
		logger.Warn("no colorschemes available for selection")
		message := "No colorschemes available."
		showToast("Empty list", message)
		return
	}
	// Create a list primitive
	schemeListWidget := tview.NewList().ShowSecondaryText(false).
		SetSelectedBackgroundColor(tcell.ColorGray)
	schemeListWidget.SetTitle("Select Colorscheme").SetBorder(true)
	currentScheme := "default"
	for name := range colorschemes {
		if tview.Styles == colorschemes[name] {
			currentScheme = name
			break
		}
	}
	currentSchemeIndex := -1
	for i, scheme := range schemeNames {
		if scheme == currentScheme {
			currentSchemeIndex = i
		}
		schemeListWidget.AddItem(scheme, "", 0, nil)
	}
	// Set the current selection if found
	if currentSchemeIndex != -1 {
		schemeListWidget.SetCurrentItem(currentSchemeIndex)
	}
	schemeListWidget.SetSelectedFunc(func(index int, mainText string, secondaryText string, shortcut rune) {
		// Update the colorscheme
		if theme, ok := colorschemes[mainText]; ok {
			tview.Styles = theme
			go func() {
				app.QueueUpdateDraw(func() {
					updateWidgetColors(&theme)
				})
			}()
		}
		// Remove the popup page
		pages.RemovePage("colorschemeSelectionPopup")
		app.SetFocus(textArea)
	})
	schemeListWidget.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape {
			pages.RemovePage("colorschemeSelectionPopup")
			app.SetFocus(textArea)
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'x' {
			pages.RemovePage("colorschemeSelectionPopup")
			app.SetFocus(textArea)
			return nil
		}
		return event
	})
	// Add modal page and make it visible
	pages.AddPage("colorschemeSelectionPopup", modal(schemeListWidget, 40, len(schemeNames)+2), true, true)
	app.SetFocus(schemeListWidget)
}
