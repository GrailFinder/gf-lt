package main

import (
	"encoding/json"
	"fmt"
	"gf-lt/models"
	"gf-lt/tools"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"
	"gitlab.com/diamondburned/ueberzug-go"
)

var (
	termCols, termRows int
	sttTranscribing    bool
	exportDir          string // initialized after config load, see init() in bot.go
)

func isFullScreenPageActive() bool {
	name, _ := pages.GetFrontPage()
	return name != "main"
}

// pageOwnsKeys reports whether the front page handles its own keys, so the
// global bindings on the main page must stay out of the way. Every full-screen
// page (chat table, help, file picker, popups) closes itself on Esc; toasts are
// excluded because they are transient overlays that dismiss themselves.
func pageOwnsKeys() bool {
	if pages == nil {
		return false
	}
	name, _ := pages.GetFrontPage()
	return name != "" && name != "main" && !strings.HasPrefix(name, toastPagePrefix)
}

// frontToastName returns the name of the fullscreen toast that is in front, or
// "" when no toast is showing.
func frontToastName() string {
	if pages == nil {
		return ""
	}
	if name, _ := pages.GetFrontPage(); strings.HasPrefix(name, toastPagePrefix) {
		return name
	}
	return ""
}

// helpKeyCapture drives the F12 help page: Esc, x and Enter close it, scrolling
// keys go through to the text view, and everything else is swallowed so no
// global binding fires behind the page.
func helpKeyCapture(event *tcell.EventKey) *tcell.EventKey {
	if event.Key() == tcell.KeyEnter {
		return event
	}
	if event.Key() == tcell.KeyEscape || (event.Key() == tcell.KeyRune && event.Rune() == 'x') {
		pages.RemovePage(helpPage)
		return nil
	}
	// Allow scrolling keys to pass through to the TextView.
	switch event.Key() {
	case tcell.KeyUp, tcell.KeyDown,
		tcell.KeyPgUp, tcell.KeyPgDn,
		tcell.KeyHome, tcell.KeyEnd:
		return event
	}
	if event.Key() == tcell.KeyRune {
		switch event.Rune() {
		case 'j', 'k', 'g', 'G':
			return event
		}
	}
	return nil
}

// transcriptKeyCapture is the key handler for the chat transcript (textView).
// It is a named function so the vim-style bindings can be exercised without a
// running tview application.
//
// j and k jump between user messages instead of scrolling a single line: the
// arrow keys still scroll, and the transcript is long enough that stepping a
// line at a time is rarely what the key is wanted for. Every other vim-style
// key keeps its old meaning.
func transcriptKeyCapture(event *tcell.EventKey) *tcell.EventKey {
	if event.Key() != tcell.KeyRune {
		return event
	}
	switch event.Rune() {
	case 'j':
		// Next user message (towards the end of the chat).
		if idx := jumpToUserMsg(1); idx >= 0 {
			showToast("msg", fmt.Sprintf("user msg (%d)", idx))
		}
		return nil
	case 'k':
		// Previous user message (towards the start of the chat).
		if idx := jumpToUserMsg(-1); idx >= 0 {
			showToast("msg", fmt.Sprintf("user msg (%d)", idx))
		}
		return nil
	case 'g':
		textView.ScrollToBeginning()
		return nil
	case 'G':
		textView.ScrollToEnd()
		return nil
	case '/':
		showSearchBar()
		return nil
	case 'n':
		searchNext()
		return nil
	case 'N':
		searchPrev()
		return nil
	}
	return event
}

// inputAreaKeyCapture is the key handler for the message input box. It only
// intercepts Insert for a clipboard paste and lets every rune through, so
// typing stays ordinary typing: the j/k message jump belongs to the transcript
// handler alone and must never be installed here.
func inputAreaKeyCapture(event *tcell.EventKey) *tcell.EventKey {
	if event.Key() != tcell.KeyInsert {
		return event
	}
	// Shift+Insert is the terminal's own paste: xterm and friends send it as
	// KeyInsert with ModShift and then stream the selection in as input.
	// Reading the clipboard here as well duplicates the text, and doing that
	// read on the event goroutine while the terminal is still writing the
	// paste is how the two sides end up waiting on each other.
	if event.Modifiers()&tcell.ModShift != 0 {
		return event
	}
	pasteFromClipboardAsync()
	return nil
}

var (
	pages                  *tview.Pages
	textArea               *tview.TextArea
	editArea               *tview.TextArea
	toolCallEditArea       *tview.TextArea
	editImageInfoView      *tview.TextView
	textView               *tview.TextView
	liveView               *tview.TextView
	statusLineWidget       *tview.TextView
	helpView               *tview.TextView
	flex                   *tview.Flex
	bottomFlex             *tview.Flex
	notificationWidget     *tview.TextView
	imgView                *tview.Image
	defaultImage           string // initialized after config load, see init() in bot.go
	indexPickWindow        *tview.InputField
	forkPickWindow         *tview.InputField
	renameWindow           *tview.InputField
	roleEditWindow         *tview.InputField
	shellInput             *tview.InputField
	shellDir               string // shell mode cwd; starts at the launch dir, not FilePickerDir
	confirmModal           *tview.Modal
	currentConfirmResultCh chan<- bool
	toastTimer             *time.Timer
	confirmPageName        = "confirm"
	fullscreenMode         bool
	positionVisible        bool = true
	ueberzugAvailable      bool = false
	currentChatOverlayImg  *ueberzug.Image
	overlayLastRow         int = -1
	overlayLastMsgIdx      int = -1
	cachedSlotTokens       int // actual token count from llama.cpp /slots, fetched after each response
	// pages
	historyPage    = "historyPage"
	agentPage      = "agentPage"
	editMsgPage    = "editMsgPage"
	roleEditPage   = "roleEditPage"
	helpPage       = "helpPage"
	renamePage     = "renamePage"
	RAGPage        = "RAGPage"
	dbTablesPage   = "dbTables"
	propsPage      = "propsPage"
	codeBlockPage  = "codeBlockPage"
	imgPage        = "imgPage"
	filePickerPage = "filePicker"
	imagesPage     = "imagesPage"
	// For overlay search functionality
	searchField    *tview.InputField
	searchPageName = "searchOverlay"
	forkPageName   = "forkOverlay"
	// Toast overlays are named toast-<nanos> so several can stack; the prefix is
	// what tells them apart from pages that own their keys.
	toastPagePrefix = "toast-"
	bottomFlexSize  = 4
	// help text
	helpText = `
[yellow]Esc[white]: send msg; while a page/table is open it closes that page instead
[yellow]PgUp/Down[white]: switch focus between input and chat widgets
[yellow]F1[white]: manage chats (load/rename/delete/import json; in the table d: only chats started in this dir)
[yellow]F2[white]: regen last
[yellow]F3[white]: delete last msg
[yellow]F4[white]: edit msg
[yellow]F5[white]: toggle fullscreen for input/chat window
[yellow]F6[white]: interrupt bot resp
[yellow]F7[white]: copy last msg to clipboard (linux xclip or wl-copy)
[yellow]F8[white]: copy n msg to clipboard (linux xclip or wl-copy)
[yellow]F9[white]: table to copy from; with all code blocks
[yellow]F10[white]: switch if LLM will respond on this message (for user to write multiple messages in a row)
[yellow]F11[white]: toggle live conversation (auto-send speech, barge-in, tools off)
[yellow]F12[white]: show this help page
[yellow]Ctrl+][white]: save current chat to database
[yellow]Ctrl+w[white]: resume generation on the last msg
[yellow]Ctrl+s[white]: load new char/agent (or create a new card from the same menu)
[yellow]Ctrl+e[white]: export chat to json file
[yellow]Ctrl+c[white]: close programm
[yellow]Ctrl+n[white]: start a new chat
[yellow]Ctrl+o[white]: open image file picker
[yellow]Ctrl+p[white]: props edit form (min-p, dry, proactive mode, etc.)
[yellow]Ctrl+v[white]: show API link selection popup to choose current API
[yellow]Ctrl+r[white]: start/stop recording from your microphone (needs an STT server)
[yellow]Ctrl+t[white]: (un)collapse tool messages
[yellow]Ctrl+l[white]: show model selection popup to choose current model
[yellow]Ctrl+k[white]: switch tool use (recommend tool use to llm after user msg)
[yellow]Ctrl+a[white]: interrupt tts (needs tts server)
[yellow]Alt+0[white]: replay last message via tts (needs tts server)
[yellow]Ctrl+g[white]: open RAG file manager (load files for context retrieval)
[yellow]Ctrl+y[white]: list loaded RAG files (view and manage loaded files)
[yellow]Ctrl+q[white]: show user role selection popup to choose who sends next msg as
[yellow]Ctrl+x[white]: show bot role selection popup to choose which agent responds next
[yellow]Alt+1[white]: toggle shell mode (execute commands locally)
[yellow]Alt+2[white]: toggle auto-scrolling (for reading while LLM types)
[yellow]Alt+3[white]: summarize chat history and start new chat with summary as tool response
[yellow]Alt+4[white]: edit msg role
[yellow]Alt+5[white]: toggle system and tool messages display
[yellow]Alt+6[white]: toggle status line visibility
[yellow]Alt+7[white]: toggle role injection (inject role in messages)
[yellow]Alt+8[white]: show char img or last picked img
[yellow]Alt+9[white]: warm up (load) selected llama.cpp model
[yellow]Alt+t[white]: toggle thinking blocks visibility (collapse/expand <think> blocks)
[yellow]Ctrl+t[white]: toggle tool call/response visibility (collapsed mode shows last tool, args and output preview)
[yellow]Alt+i[white]: show colorscheme selection popup
[yellow]Alt+p[white]: show images from current chat (preview, attach to next msg)
[yellow]Alt+x[white]: clear the text area input
[yellow]Insert[white]: paste from clipboard to the text area (use it instead shift+insert)

=== scrolling chat window (some keys similar to vim) ===
[yellow]arrows up/down[white]: scroll up and down
[yellow]j/k[white]: jump to the next / previous user message
[yellow]gg/G[white]: jump to the begging / end of the chat
[yellow]/[white]: start searching for text
[yellow]n[white]: go to next search result
[yellow]N[white]: go to previous search result

=== tables (chat history, agent pick, file pick, properties) ===
[yellow]x[white]/[yellow]Esc[white]: to exit the table page
[yellow]d[white]: (in chat history table) toggle between all chats and only the ones started in the current directory; the dir each chat was started in is shown in the "Started In" column

=== filepicker ===
[yellow]s[white]: (in file picker) set current dir as FilePickerDir
[yellow]x[white]/[yellow]Esc[white]: to exit

=== shell mode ===
	shell commands run in the directory gf-lt was launched from (shown in the prompt),
	independently of FilePickerDir
	[yellow]cd <dir>[white]: change the shell's working directory (bare cd or cd ~ goes home)
	[yellow]@<match>->Tab[white]: complete a file path in the input box and the shell prompt
	(Type it at the start of the text or after a space; returns paths relative to FilePickerDir for the chat input and to the shell dir for the prompt. Up to 20 matches over 3 levels, best match first.)

=== status line ===
%s

Press <Esc>, <Enter> or 'x' to return
`
)

const (
	livePanelThinking    = "thinking"
	livePanelResponse    = "response"
	liveThinkingTailRows = 3
	liveResponseMaxRows  = 8
	livePanelKeepBytes   = 32768
)

var (
	livePanelMu         sync.Mutex
	livePanelKind       string
	livePanelText       string
	livePanelLastHeight = -1
)

// tailString returns the last max bytes of s without splitting a UTF-8 rune.
func tailString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	i := len(s) - max
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}

// setLivePanel updates the live bottom panel (model thinking / streaming reply)
// without touching the committed transcript.
func setLivePanel(kind, text string) {
	if cfg == nil || cfg.CLIMode {
		return
	}
	text = tailString(text, livePanelKeepBytes)
	livePanelMu.Lock()
	changed := livePanelKind != kind || livePanelText != text
	livePanelKind, livePanelText = kind, text
	livePanelMu.Unlock()
	if changed && app != nil {
		app.Draw()
	}
}

func clearLivePanel() {
	livePanelMu.Lock()
	changed := livePanelKind != "" || livePanelText != ""
	livePanelKind, livePanelText = "", ""
	livePanelMu.Unlock()
	if changed && app != nil {
		app.Draw()
	}
}

// livePanelDisplayLines renders the tail that fits in the active widget.
// Style tags are added after wrapping so they do not affect the row count.
func livePanelDisplayLines(kind, text string, width int) []string {
	if width <= 0 {
		width = 80
	}
	switch kind {
	case livePanelThinking:
		plain := strings.TrimSpace(text)
		plain = strings.TrimPrefix(plain, "<think>")
		plain = strings.TrimSuffix(plain, "</think>")
		plain = strings.TrimSpace(plain)
		if plain == "" {
			return []string{"[gray::i]thinking>[-:-:-]"}
		}
		wrapped := tview.WordWrap(plain, width)
		if len(wrapped) > liveThinkingTailRows {
			wrapped = wrapped[len(wrapped)-liveThinkingTailRows:]
		}
		// Keep a header plus the tail rows so the block is distinguishable
		// from the committed transcript.
		header := "[gray::i]thinking>[-:-:-]"
		if len(wrapped) >= liveThinkingTailRows {
			header = fmt.Sprintf("[gray::i]thinking> … (%d lines)[-:-:-]", len(tview.WordWrap(plain, width)))
		}
		lines := make([]string, 0, len(wrapped)+1)
		lines = append(lines, header)
		for _, line := range wrapped {
			lines = append(lines, "[gray::i]"+tview.Escape(line)+"[-:-:-]")
		}
		return lines
	case livePanelResponse:
		wrapped := tview.WordWrap(text, width)
		if len(wrapped) == 0 {
			return nil
		}
		if len(wrapped) > liveResponseMaxRows {
			wrapped = wrapped[len(wrapped)-liveResponseMaxRows:]
		}
		lines := make([]string, 0, len(wrapped))
		for _, line := range wrapped {
			lines = append(lines, tview.Escape(line))
		}
		return lines
	}
	return nil
}

// addLiveViewToFlex appends the live panel with height 0; resizeLiveView sets
// the real height on the next draw so a rebuilt flex never keeps a stale size.
func addLiveViewToFlex() {
	if flex == nil || liveView == nil {
		return
	}
	flex.AddItem(liveView, 0, 0, false)
	livePanelLastHeight = -1
}

// resizeLiveView fits the live panel to its tail, capped so it never swallows
// the transcript. Runs from BeforeDrawFunc on the tview main goroutine.
func resizeLiveView(width, maxHeight int) {
	if flex == nil || liveView == nil {
		return
	}
	livePanelMu.Lock()
	kind, text := livePanelKind, livePanelText
	livePanelMu.Unlock()
	lines := livePanelDisplayLines(kind, text, width)
	if kind == "" || len(lines) == 0 {
		if livePanelLastHeight != 0 {
			if liveView.GetText(false) != "" {
				liveView.SetText("")
			}
			flex.ResizeItem(liveView, 0, 0)
			livePanelLastHeight = 0
		}
		return
	}
	maxRows := liveResponseMaxRows
	if kind == livePanelThinking {
		maxRows = liveThinkingTailRows + 1
	}
	if maxHeight > 4 {
		if avail := maxHeight - 4; avail < maxRows {
			maxRows = avail
		}
	}
	if maxRows < 1 {
		maxRows = 1
	}
	if len(lines) > maxRows {
		lines = lines[len(lines)-maxRows:]
	}
	rendered := strings.Join(lines, "\n")
	if liveView.GetText(false) != rendered {
		liveView.SetText(rendered)
	}
	if livePanelLastHeight != len(lines) {
		flex.ResizeItem(liveView, len(lines), 0)
		livePanelLastHeight = len(lines)
	}
}

func setShellMode(enabled bool) {
	shellMode = enabled
	go func() {
		app.QueueUpdateDraw(func() {
			updateFlexLayout()
		})
	}()
}

// showToast displays a temporary notification in the bottom-right corner.
// It auto-hides after 3 seconds.
// confirmResultMu guards currentConfirmResultCh: the consumer goroutine installs
// the channel of the prompt it is showing and the modal's input handlers answer
// through it. Without the guard a stray keypress could write to the channel of a
// prompt that is no longer on screen.
var confirmResultMu sync.Mutex

// setConfirmResultTarget points the modal's answer handlers at ch.
func setConfirmResultTarget(ch chan bool) {
	confirmResultMu.Lock()
	currentConfirmResultCh = ch
	confirmResultMu.Unlock()
}

// clearConfirmResultTarget unhooks ch, but only if it is still the current one.
func clearConfirmResultTarget(ch chan bool) {
	confirmResultMu.Lock()
	if currentConfirmResultCh == ch {
		currentConfirmResultCh = nil
	}
	confirmResultMu.Unlock()
}

// answerConfirm delivers the modal's answer without ever blocking the tview
// event goroutine. A second keypress (or a press after the request was
// withdrawn) has nobody listening, and a blocking send there freezes the UI.
func answerConfirm(approved bool) bool {
	confirmResultMu.Lock()
	ch := currentConfirmResultCh
	confirmResultMu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- approved:
		return true
	default:
		return false
	}
}

func showToast(title, message string) {
	if cfg.UseNotifySend {
		_ = notifySendFunc(title, message)
		return
	}
	if cfg.CLIMode {
		return
	}
	// The toast draws into the main TUI layout; without one (unit tests, or a
	// teardown in progress) there is nothing to show it in.
	if notificationWidget == nil || flex == nil {
		return
	}
	sanitize := func(s string, maxLen int) string {
		sanitized := strings.Map(func(r rune) rune {
			if r < 32 && r != '\t' {
				return -1
			}
			return r
		}, s)
		if len(sanitized) > maxLen {
			sanitized = sanitized[:maxLen-3] + "..."
		}
		return sanitized
	}
	title = sanitize(title, 50)
	message = sanitize(message, 197)
	if toastTimer != nil {
		toastTimer.Stop()
	}
	// show blocking notification to not mess up flex
	if fullscreenMode {
		notification := tview.NewTextView().
			SetTextAlign(tview.AlignCenter).
			SetDynamicColors(true).
			SetRegions(true).
			SetText(fmt.Sprintf("[yellow]%s[-]\n", message)).
			SetChangedFunc(func() {
				app.Draw()
			})
		notification.SetTitleAlign(tview.AlignLeft).
			SetBorder(true).
			SetTitle(title)
		// Wrap it in a full‑screen Flex to position it in the top‑right corner.
		// Outer Flex (row) pushes content to the top; inner Flex (column) pushes to the right.
		background := tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false). // top spacer
			AddItem(tview.NewFlex().SetDirection(tview.FlexColumn).
				AddItem(nil, 0, 1, false).          // left spacer
				AddItem(notification, 40, 1, true), // notification width 40
				5, 1, false) // notification height 5
		// Generate a unique page name (e.g., using timestamp) to allow multiple toasts.
		pageName := fmt.Sprintf("%s%d", toastPagePrefix, time.Now().UnixNano())
		pages.AddPage(pageName, background, true, true)
		// Auto‑dismiss after 2 seconds, since blocking is more annoying
		time.AfterFunc(2*time.Second, func() {
			app.QueueUpdateDraw(func() {
				if pages.HasPage(pageName) {
					pages.RemovePage(pageName)
				}
			})
		})
		return
	}
	notificationWidget.SetTitle(title)
	notificationWidget.SetText(fmt.Sprintf("[yellow]%s[-]", message))
	go func() {
		app.QueueUpdateDraw(func() {
			flex.RemoveItem(bottomFlex)
			flex.RemoveItem(statusLineWidget)
			bottomFlex = tview.NewFlex().SetDirection(tview.FlexColumn).
				AddItem(textArea, 0, 1, true).
				AddItem(notificationWidget, 40, 1, false)
			// flex.AddItem(bottomFlex, 0, 10, true)
			flex.AddItem(bottomFlex, bottomFlexSize, 0, true)
			addStatusLineToFlex()
		})
	}()
	toastTimer = time.AfterFunc(3*time.Second, func() {
		app.QueueUpdateDraw(func() {
			flex.RemoveItem(bottomFlex)
			flex.RemoveItem(statusLineWidget)
			bottomFlex = tview.NewFlex().SetDirection(tview.FlexColumn).
				AddItem(textArea, 0, 1, true).
				AddItem(notificationWidget, 0, 0, false)
			flex.AddItem(bottomFlex, bottomFlexSize, 0, true)
			addStatusLineToFlex()
		})
	})
}

// openImportChatsTable lists the JSON files in the export directory and shows
// the import table. Reachable from the F1 "manage chats" menu ("import json").
func openImportChatsTable() {
	filelist, err := os.ReadDir(exportDir)
	if err != nil {
		showToast("failed to load exports", err.Error())
		return
	}
	fli := []string{}
	for _, f := range filelist {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		fpath := path.Join(exportDir, f.Name())
		fli = append(fli, fpath)
	}
	exportsTable := makeImportChatTable(fli)
	page := makeKeyedPage(exportsTable,
		fmt.Sprintf("exports (%d) — %s", len(fli), exportDir),
		"[yellow]left/right[white]: pick the action column | [yellow]Enter[white]: load the file | "+
			"[yellow]x[white]/[yellow]Esc[white]: close",
		3)
	pages.AddPage(historyPage, page, true, true)
	updateStatusLine()
}

func initTUI() {
	// Try to initialize ueberzug for image overlay support
	if err := ueberzug.Initialize(); err != nil {
		logger.Debug("ueberzug not available", "error", err)
		ueberzugAvailable = false
	} else {
		logger.Info("ueberzug initialized successfully")
		ueberzugAvailable = true
	}
	// Start background goroutine to update model color cache
	startModelColorUpdater()
	go func() {
		// Tell the tools package a human is reachable. Until this runs, every
		// confirmation request is denied immediately instead of blocking.
		tools.RegisterConfirmConsumer()
		defer tools.UnregisterConfirmConsumer()
		for req := range tools.ConfirmChan {
			if app == nil {
				select {
				case req.Result <- false:
				default:
				}
				continue
			}
			resultCh := make(chan bool, 1)
			setConfirmResultTarget(resultCh)
			confirmModal.SetText(fmt.Sprintf(
				"⚠️ LLM is requesting a dangerous command:\n\n%s\n\nTool: %s\n\nDo you want to allow this?",
				req.Command, req.ToolName))
			app.QueueUpdateDraw(func() {
				pages.AddPage(confirmPageName, confirmModal, true, true)
			})
			// Three ways out, so the modal can never outlive its request: an
			// answer, the requester withdrawing it (timeout/interrupt), or this
			// side's own deadline as a backstop if the withdraw is missed.
			var approved bool
			answered := false
			select {
			case approved = <-resultCh:
				answered = true
			case <-req.Withdraw:
			case <-time.After(tools.ConfirmTimeout):
			}
			clearConfirmResultTarget(resultCh)
			if answered {
				select {
				case req.Result <- approved:
				default:
				}
			} else {
				// Take the stale prompt down: leaving it up is what made every
				// later confirmation fail instantly behind a dead window.
				app.QueueUpdateDraw(func() {
					if pages.HasPage(confirmPageName) {
						pages.RemovePage(confirmPageName)
					}
					pages.SwitchToPage("main")
				})
			}
		}
	}()
	tview.Styles = colorschemes["default"]
	app = tview.NewApplication()
	app.SetBeforeDrawFunc(func(screen tcell.Screen) bool {
		w, h := screen.Size()
		resizeStatusLine(w, h)
		resizeLiveView(w, h)
		return false
	})
	// Capture terminal size using tcell
	if screen, err := tcell.NewScreen(); err == nil {
		if err := screen.Init(); err == nil {
			termCols, termRows = screen.Size()
			screen.Fini()
		}
	}
	pages = tview.NewPages()
	// The shell is a real local shell: its cwd is where gf-lt was started, not
	// the configured file-picker/agent root (FilePickerDir).
	if wd, err := os.Getwd(); err == nil {
		shellDir = wd
	} else {
		shellDir = cfg.FilePickerDir
	}
	shellInput = tview.NewInputField().
		SetLabel(fmt.Sprintf("[%s]$ ", shellDir)). // dynamic prompt
		SetFieldWidth(0).
		SetDoneFunc(func(key tcell.Key) {
			if key == tcell.KeyEnter {
				cmd := shellInput.GetText()
				if cmd == "" || executeCommandAndDisplay(cmd) {
					shellInput.SetText("")
				}
			}
		})
	// Copy your file completion logic to shellInput's InputCapture
	shellInput.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if !shellMode {
			return event
		}
		// Handle Up arrow for history previous
		if event.Key() == tcell.KeyUp {
			if len(shellHistory) > 0 {
				if shellHistoryPos < len(shellHistory)-1 {
					shellHistoryPos++
					shellInput.SetText(shellHistory[len(shellHistory)-1-shellHistoryPos])
				}
			}
			return nil
		}
		// Handle Down arrow for history next
		if event.Key() == tcell.KeyDown {
			if shellHistoryPos > 0 {
				shellHistoryPos--
				shellInput.SetText(shellHistory[len(shellHistory)-1-shellHistoryPos])
			} else if shellHistoryPos == 0 {
				shellHistoryPos = -1
				shellInput.SetText("")
			}
			return nil
		}
		// Reset history position when user types
		if event.Key() == tcell.KeyRune {
			shellHistoryPos = -1
		}
		// Handle Tab key for @ file completion. The token is resolved from the
		// text itself, so Tab outside one (or on an email address) does
		// nothing instead of completing something the user did not ask for.
		if event.Key() == tcell.KeyTab && shellMode {
			showShellFileCompletionPopup()
			return nil
		}
		return event
	})
	confirmModal = tview.NewModal().
		SetText("You are trying to send an empty message.\nIt makes sense if the last message in the chat is from you.\nAre you sure?").
		AddButtons([]string{"Yes", "No"}).
		SetButtonBackgroundColor(tcell.ColorBlack).
		SetButtonTextColor(tcell.ColorWhite).
		SetDoneFunc(func(buttonIndex int, buttonLabel string) {
			answerConfirm(buttonLabel == "Yes")
			pages.SwitchToPage("main")
		})
	confirmModal.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		// Esc means "No": it belongs to the modal now that the global bindings
		// let an open page handle its own keys.
		if event.Key() == tcell.KeyEscape {
			answerConfirm(false)
			pages.SwitchToPage("main")
			return nil
		}
		if event.Key() == tcell.KeyRune {
			switch event.Rune() {
			case 'y', 'Y':
				answerConfirm(true)
				pages.SwitchToPage("main")
				return nil
			case 'n', 'N', 'x', 'X':
				answerConfirm(false)
				pages.SwitchToPage("main")
				return nil
			}
		}
		return event
	})
	textArea = tview.NewTextArea().
		SetPlaceholder("input is multiline; press <Enter> to start the next line;\npress <Esc> to send the message.")
	textArea.SetBorder(true).SetTitle("input")
	textArea.SetInputCapture(inputAreaKeyCapture)
	// Grow the input as soon as its text changes rather than waiting for the
	// resize ticker: the TextArea scrolls its first line out of view when the
	// cursor drops below the still-small box, and doing the layout in the same
	// frame keeps that from ever being visible.
	textArea.SetChangedFunc(scheduleTextAreaResize)
	textView = tview.NewTextView().
		SetDynamicColors(true).
		SetRegions(true).
		SetChangedFunc(func() {
			// INFO:
			// https://github.com/rivo/tview/wiki/Concurrency#event-handlers
			// although already called by default per tview specs
			// calling it explicitly makes text streaming to look more smooth
			app.Draw()
		})
	outputHandler = &TUIOutputHandler{tv: textView}
	notificationWidget = tview.NewTextView().
		SetTextAlign(tview.AlignCenter).
		SetDynamicColors(true).
		SetRegions(true).
		SetChangedFunc(func() {
		})
	notificationWidget.SetBorder(true).SetTitle("notification")
	bottomFlex = tview.NewFlex().SetDirection(tview.FlexColumn).
		AddItem(textArea, 0, 1, true).
		AddItem(notificationWidget, 0, 0, false)
	//
	flex = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(textView, 0, 40, false)
	addLiveViewToFlex()
	flex.AddItem(bottomFlex, bottomFlexSize, 0, true)
	addStatusLineToFlex()
	// textView.SetBorder(true).SetTitle("chat")
	textView.SetDoneFunc(func(key tcell.Key) {
		if key == tcell.KeyEnter {
			if len(searchResults) > 0 { // Check if a search is active
				hideSearchBar()           // Hide the search bar if visible
				searchResults = nil       // Clear search results
				searchResultLengths = nil // Clear search result lengths
				originalTextForSearch = ""
				textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys)) // Reset text without search regions
				colorText()                                                  // Apply normal chat coloring
			} else {
				// Original logic if no search is active
				currentSelection := textView.GetHighlights()
				if len(currentSelection) > 0 {
					textView.Highlight()
				} else {
					textView.Highlight("0").ScrollToHighlight()
				}
			}
		}
	})
	textView.SetInputCapture(transcriptKeyCapture)
	focusSwitcher[textArea] = textView
	focusSwitcher[textView] = textArea
	liveView = tview.NewTextView().
		SetDynamicColors(true).
		SetWrap(true)
	statusLineWidget = tview.NewTextView().
		SetDynamicColors(true).
		SetTextAlign(tview.AlignCenter)
	// // vertical text center alignment
	// statusLineWidget.SetDrawFunc(func(screen tcell.Screen, x, y, w, h int) (int, int, int, int) {
	// 	y += h / 2
	// 	return x, y, w, h
	// })
	notificationWidget.SetDrawFunc(func(screen tcell.Screen, x, y, w, h int) (int, int, int, int) {
		y += h / 2
		return x, y, w, h
	})
	// Initially set up flex without search bar
	flex = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(textView, 0, 40, false)
	addLiveViewToFlex()
	flex.AddItem(bottomFlex, bottomFlexSize, 0, true)
	addStatusLineToFlex()
	editArea = tview.NewTextArea().
		SetPlaceholder("Replace msg...")
	editArea.SetBorder(true).SetTitle("input")
	toolCallEditArea = tview.NewTextArea().
		SetPlaceholder(`{"id": "...", "type": "function", "function": {"name": "...", "arguments": "..."}}`)
	toolCallEditArea.SetBorder(true).SetTitle("tool call JSON")
	editImageInfoView = tview.NewTextView()
	editImageInfoView.SetBorder(true).SetTitle("Images")
	editImageInfoView.SetTextColor(tcell.ColorOrange)
	editImageInfoView.SetTextAlign(tview.AlignLeft)
	saveEditMsg := func() {
		defer colorText()
		editedMsg := editArea.GetText()
		if editedMsg == "" {
			showToast("edit", "no edit provided")
			pages.RemovePage(editMsgPage)
			editMode = false
			return
		}
		chatBody.Messages[selectedIndex].SetText(editedMsg)

		tcText := toolCallEditArea.GetText()
		if tcText != "" && tcText != "[multiple tool calls — not editable]" {
			var tc models.ToolCall
			if err := json.Unmarshal([]byte(tcText), &tc); err == nil && tc.FuncCall.Name != "" {
				if tc.ID == "" {
					tc.ID = fmt.Sprintf("call_edit_%d", time.Now().UnixMilli())
				}
				chatBody.Messages[selectedIndex].ToolCalls = []models.ToolCall{tc}
			} else if err != nil {
				showToast("edit", "invalid tool call JSON")
			}
		} else if tcText == "[multiple tool calls — not editable]" {
			// leave existing ToolCalls unchanged
		} else {
			chatBody.Messages[selectedIndex].ToolCalls = nil
		}

		textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
		pages.RemovePage(editMsgPage)
		editMode = false
	}
	editArea.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape {
			saveEditMsg()
			return nil
		}
		if event.Key() == tcell.KeyCtrlO {
			filePicker := makeFilePicker()
			if filePicker != nil {
				pages.AddPage(filePickerPage, filePicker, true, true)
			}
			return nil
		}
		if event.Key() == tcell.KeyCtrlW {
			if selectedIndex >= 0 && selectedIndex < len(chatBody.Messages) {
				m := &chatBody.Messages[selectedIndex]
				if m.RemoveLastImagePart() {
					updateEditImageInfo()
					showToast("edit", "removed last image")
				} else {
					showToast("edit", "no images to remove")
				}
			}
			return nil
		}
		return event
	})
	toolCallEditArea.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEscape {
			saveEditMsg()
			return nil
		}
		return event
	})
	indexPickWindow = tview.NewInputField().
		SetLabel("Enter a msg index: ").
		SetFieldWidth(4).
		SetAcceptanceFunc(tview.InputFieldInteger).
		SetDoneFunc(func(key tcell.Key) {
			hideIndexBar()
			// colorText()
			// updateStatusLine()
		})
	roleEditWindow = tview.NewInputField().
		SetLabel("Enter new role: ").
		SetPlaceholder("e.g., user, assistant, system, tool").
		SetDoneFunc(func(key tcell.Key) {
			switch key {
			case tcell.KeyEnter:
				newRole := roleEditWindow.GetText()
				if newRole == "" {
					showToast("edit", "no role provided")
					pages.RemovePage(roleEditPage)
					return
				}
				if selectedIndex >= 0 && selectedIndex < len(chatBody.Messages) {
					chatBody.Messages[selectedIndex].Role = newRole
					textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
					colorText()
					pages.RemovePage(roleEditPage)
				}
			case tcell.KeyEscape:
				pages.RemovePage(roleEditPage)
			}
		})
	indexPickWindow.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyBackspace:
			return event
		case tcell.KeyEscape:
			// Hide the index overlay when Escape is pressed
			hideIndexBar()
			return nil
		case tcell.KeyEnter:
			si := indexPickWindow.GetText()
			siInt, err := strconv.Atoi(si)
			if err != nil {
				logger.Error("failed to convert provided index", "error", err, "si", si)
				showToast("cancel", "no index provided, copying user input")
				if err := copyToClipboard(textArea.GetText()); err != nil {
					logger.Error("failed to copy to clipboard", "error", err)
				}
				hideIndexBar() // Hide overlay instead of removing page directly
				return nil
			}
			selectedIndex = siInt
			if len(chatBody.Messages)-1 < selectedIndex || selectedIndex < 0 {
				msg := "chosen index is out of bounds, will copy user input"
				logger.Warn(msg, "index", selectedIndex)
				showToast("error", msg)
				if err := copyToClipboard(textArea.GetText()); err != nil {
					logger.Error("failed to copy to clipboard", "error", err)
				}
				hideIndexBar() // Hide overlay instead of removing page directly
				return nil
			}
			m := chatBody.Messages[selectedIndex]
			switch {
			case roleEditMode:
				hideIndexBar() // Hide overlay first
				// Set the current role as the default text in the input field
				roleEditWindow.SetText(m.Role)
				pages.AddPage(roleEditPage, roleEditWindow, true, true)
				roleEditMode = false // Reset the flag
			case editMode:
				hideIndexBar() // Hide overlay first
				editFlex := tview.NewFlex().SetDirection(tview.FlexRow).
					AddItem(editArea, 0, 3, true).
					AddItem(editImageInfoView, 4, 0, false).
					AddItem(toolCallEditArea, 0, 2, false)
				pages.AddPage(editMsgPage, editFlex, true, true)
				editArea.SetText(m.GetText(), true)
				if len(m.ToolCalls) == 1 {
					tcJSON, _ := json.MarshalIndent(m.ToolCalls[0], "", "  ")
					toolCallEditArea.SetText(string(tcJSON), true)
					toolCallEditArea.SetDisabled(false)
				} else if len(m.ToolCalls) > 1 {
					toolCallEditArea.SetText("[multiple tool calls — not editable]", false)
					toolCallEditArea.SetDisabled(true)
				} else {
					toolCallEditArea.SetText("", true)
					toolCallEditArea.SetDisabled(false)
				}
				updateEditImageInfo()
			default:
				msgText := m.GetText()
				if err := copyToClipboard(msgText); err != nil {
					logger.Error("failed to copy to clipboard", "error", err)
				}
				previewLen := min(30, len(msgText))
				notification := fmt.Sprintf("msg '%s' was copied to the clipboard", msgText[:previewLen])
				showToast("copied", notification)
				hideIndexBar() // Hide overlay after copying
			}
			return nil
		default:
			return event
		}
	})
	forkPickWindow = tview.NewInputField().
		SetLabel("Fork from msg index (empty=new chat): ").
		SetFieldWidth(4).
		SetAcceptanceFunc(tview.InputFieldInteger).
		SetDoneFunc(func(key tcell.Key) {
			hideForkBar()
		})
	forkPickWindow.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyEscape:
			hideForkBar()
			forkMode = false
			return nil
		case tcell.KeyEnter:
			forkMode = false
			si := forkPickWindow.GetText()
			hideForkBar()
			if si == "" {
				startNewChat(true)
				return nil
			}
			siInt, err := strconv.Atoi(si)
			if err != nil || siInt < 0 {
				showToast("cancel", "invalid index, starting new chat")
				startNewChat(true)
				return nil
			}
			if siInt >= len(chatBody.Messages) {
				showToast("error", "index out of bounds, starting new chat")
				startNewChat(true)
				return nil
			}
			if botRespMode.Load() {
				showToast("error", "cannot fork while bot is responding")
				return nil
			}
			forkChat(siInt)
			return nil
		default:
			return event
		}
	})
	//
	renameWindow = tview.NewInputField().
		SetLabel("Enter a msg index: ").
		SetFieldWidth(20).
		SetAcceptanceFunc(tview.InputFieldMaxLength(100)).
		SetDoneFunc(func(key tcell.Key) {
			pages.RemovePage(renamePage)
		})
	renameWindow.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEnter {
			nname := renameWindow.GetText()
			if nname == "" {
				return event
			}
			currentChat := chatMap[activeChatName]
			delete(chatMap, activeChatName)
			currentChat.Name = nname
			activeChatName = nname
			chatMap[activeChatName] = currentChat
			_, err := store.UpsertChat(currentChat)
			if err != nil {
				logger.Error("failed to upsert chat", "error", err, "chat", currentChat)
			}
			notification := fmt.Sprintf("renamed chat to '%s'", activeChatName)
			showToast("renamed", notification)
		}
		return event
	})
	//
	searchField = tview.NewInputField().
		SetPlaceholder("Search... (Enter: search)").
		SetDoneFunc(func(key tcell.Key) {
			if key == tcell.KeyEscape {
				hideSearchBar()
				return
			}
			if key == tcell.KeyEnter {
				term := searchField.GetText()
				if term == "" {
					// If the search term is empty, cancel the search
					hideSearchBar()
					searchResults = nil
					searchResultLengths = nil
					originalTextForSearch = ""
					textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
					colorText()
					return
				} else {
					performSearch(term)
					// Keep focus on textView after search
					app.SetFocus(textView)
					hideSearchBar()
				}
			}
		})
	searchField.SetBorder(true).SetTitle("Search")
	// Note: Initially hide the search field (handled by not showing it in the layout)
	//
	helpView = tview.NewTextView().SetDynamicColors(true).
		SetText(fmt.Sprintf(helpText, makeStatusLine())).
		SetDoneFunc(func(key tcell.Key) {
			pages.RemovePage(helpPage)
		})
	helpView.SetInputCapture(helpKeyCapture)
	//
	imgView = tview.NewImage()
	imgView.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEnter || event.Key() == tcell.KeyEscape {
			pages.RemovePage(imgPage)
			return event
		}
		if isASCII(string(event.Rune())) {
			pages.RemovePage(imgPage)
			return event
		}
		return nil
	})
	//
	textArea.SetMovedFunc(func() {
		taResizeDirty.Store(true)
		updateStatusLine()
	})
	updateStatusLine()
	textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
	colorText()
	if cfg.AutoScrollEnabled {
		textView.ScrollToEnd()
	}
	app.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		// The new-card form is modal and owns its keys (Tab/Backtab navigate
		// fields, Esc cancels). Global bindings below would otherwise swallow
		// Tab and turn Esc into a "send empty message" confirmation. Check for
		// the page rather than the front page so a toast overlay doesn't
		// re-enable the main bindings.
		if pages.HasPage(newCardPage) {
			return event
		}
		if event.Key() == tcell.KeyRune && event.Rune() == '5' && event.Modifiers()&tcell.ModAlt != 0 {
			// switch cfg.ShowSys
			cfg.ShowSys = !cfg.ShowSys
			textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
			colorText()
		}
		if event.Key() == tcell.KeyRune && event.Rune() == '3' && event.Modifiers()&tcell.ModAlt != 0 {
			if botRespMode.Load() || toolRunningMode.Load() {
				showToast("error", "cannot summarize while busy")
				return nil
			}
			go summarizeAndStartNewChat()
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == '6' && event.Modifiers()&tcell.ModAlt != 0 {
			// toggle status line visibility
			if name, _ := pages.GetFrontPage(); name != "main" {
				return event
			}
			positionVisible = !positionVisible
			updateFlexLayout()
		}
		if event.Key() == tcell.KeyRune && event.Rune() == '2' && event.Modifiers()&tcell.ModAlt != 0 {
			// toggle auto-scrolling
			cfg.AutoScrollEnabled = !cfg.AutoScrollEnabled
			status := "disabled"
			if cfg.AutoScrollEnabled {
				status = "enabled"
			}
			showToast("autoscroll", "Auto-scrolling "+status)
			updateStatusLine()
		}
		// Handle Alt+7 to toggle injectRole
		if event.Key() == tcell.KeyRune && event.Rune() == '7' && event.Modifiers()&tcell.ModAlt != 0 {
			injectRole = !injectRole
			updateStatusLine()
		}
		// Handle Ctrl+] to save chat to database
		if event.Key() == tcell.KeyCtrlRightSq {
			if err := updateStorageChat(activeChatName, chatBody.Messages); err != nil {
				logger.Error("failed to save chat", "error", err)
				showToast("error", "failed to save chat")
			} else {
				showToast("info", "chat saved")
			}
			return nil
		}
		// Handle Alt+T to toggle thinking block visibility
		if event.Key() == tcell.KeyRune && event.Rune() == 't' && event.Modifiers()&tcell.ModAlt != 0 {
			thinkingCollapsed = !thinkingCollapsed
			clearLivePanel()
			textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
			colorText()
			if cfg.AutoScrollEnabled {
				textView.ScrollToEnd()
			}
			status := "expanded"
			if thinkingCollapsed {
				status = "collapsed"
			}
			showToast("thinking", "Thinking blocks "+status)
			return nil
		}
		// Handle Ctrl+T to toggle tool call/response visibility: hidden <-> expanded
		if event.Key() == tcell.KeyCtrlT {
			toolModeShown.Store(!toolModeShown.Load())
			textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
			colorText()
			status := "hidden"
			if toolModeShown.Load() {
				status = "expanded"
			}
			showToast("tools", "Tool calls/responses "+status)
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'i' && event.Modifiers()&tcell.ModAlt != 0 {
			if isFullScreenPageActive() {
				return event
			}
			showColorschemeSelectionPopup()
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'x' && event.Modifiers()&tcell.ModAlt != 0 {
			textArea.SetText("", true)
		}
		if event.Key() == tcell.KeyF1 {
			agent := currentCardID
			if agent == "" {
				agent = roleToID[cfg.AssistantRole]
			}
			chatList, err := store.GetChatByChar(agent)
			if err != nil {
				logger.Error("failed to load chat history", "error", err)
				return nil
			}
			if len(chatList) == 0 {
				showToast("info", "no chats found for agent: "+cfg.AssistantRole)
				return nil
			}
			chatMap := make(map[string]models.Chat)
			// nameList := make([]string, len(chatList))
			for _, chat := range chatList {
				// nameList[i] = chat.Name
				chatMap[chat.Name] = chat
			}
			// curDir lets the table show where each chat was started and filter
			// to this directory (press d in the table to toggle).
			curDir := currentWorkDir()
			pages.AddPage(historyPage, makeChatPage(chatMap, curDir, chatTableDirOnly, ""), true, true)
			colorText()
			updateStatusLine()
			return nil
		}
		if event.Key() == tcell.KeyF2 && !botRespMode.Load() {
			// regen last msg
			if len(chatBody.Messages) <= 1 {
				showToast("info", "no messages to regenerate")
				return nil
			}
			popConversationUnit()
			// there is no case where user msg is regenerated
			// lastRole := chatBody.Messages[len(chatBody.Messages)-1].Role
			textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
			// go chatRound("", cfg.UserRole, textView, true, false)
			if cfg.TTS_ENABLED {
				signalTTSDone()
			}
			enqueueChatRound(&models.ChatRoundReq{Role: cfg.UserRole, Regen: true})
			return nil
		}
		if event.Key() == tcell.KeyF3 && !botRespMode.Load() {
			// delete last msg
			// check textarea text; if it ends with bot icon delete only icon:
			text := textView.GetText(true)
			assistantIcon := roleToIcon(cfg.AssistantRole)
			if strings.HasSuffix(text, assistantIcon) {
				logger.Debug("deleting assistant icon", "icon", assistantIcon)
				textView.SetText(strings.TrimSuffix(text, assistantIcon))
				colorText()
				return nil
			}
			if len(chatBody.Messages) <= 1 {
				showToast("info", "cannot delete the system prompt")
				return nil
			}
			popConversationUnit()
			textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
			if cfg.TTS_ENABLED {
				signalTTSDone()
			}
			colorText()
			return nil
		}
		if event.Key() == tcell.KeyF4 {
			// edit msg - show index input as overlay at top
			editMode = true
			showIndexBar()
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Modifiers() == tcell.ModAlt && event.Rune() == '4' {
			// edit msg role - show index input as overlay at top
			editMode = false // Reset edit mode to false to handle role editing
			showIndexBar()
			// Set a flag to indicate we're in role edit mode
			roleEditMode = true
			return nil
		}
		if event.Key() == tcell.KeyF5 {
			// toggle fullscreen
			fullscreenMode = !fullscreenMode
			focused := app.GetFocus()
			if fullscreenMode {
				if focused == textArea || focused == textView {
					flex.Clear()
					flex.AddItem(focused, 0, 1, true)
				} else {
					// if focus is not on textarea or textview, cancel fullscreen
					fullscreenMode = false
				}
			} else {
				// focused is the fullscreened widget here
				updateFlexLayout()
			}
			return nil
		}
		if event.Key() == tcell.KeyF6 {
			// A shell-mode command runs in the background too; F6 is the
			// interrupt key, so stop it along with any LLM round.
			if cancelShellCommand() {
				logger.Info("F6: cancelled running shell command")
			}
			interruptResp.Store(true)
			// Also tear the request down: while the model has not produced its
			// first byte the read loop is not running, so the flag alone would
			// not be noticed until the server finally answers.
			if !cancelInFlightRequest() {
				logger.Debug("F6: no request in flight to cancel")
			}
			// A tool parked on a confirmation prompt is not in the read loop
			// either; without this F6 left it waiting for the full timeout.
			if tools.CancelPendingConfirmation() {
				logger.Info("F6: withdrew a pending confirmation prompt")
			}
			botRespMode.Store(false)
			toolRunningMode.Store(false)
			return nil
		}
		if event.Key() == tcell.KeyF7 {
			// copy msg to clipboard
			editMode = false
			idx := lastNonStampIndex(chatBody.Messages)
			if idx < 0 {
				showToast("info", "no messages to copy")
				return nil
			}
			m := chatBody.Messages[idx]
			msgText := m.GetText()
			if err := copyToClipboard(msgText); err != nil {
				logger.Error("failed to copy to clipboard", "error", err)
			}
			previewLen := min(30, len(msgText))
			notification := fmt.Sprintf("msg '%s' was copied to the clipboard", msgText[:previewLen])
			showToast("copied", notification)
			return nil
		}
		if event.Key() == tcell.KeyF8 {
			// copy msg to clipboard
			editMode = false
			showIndexBar()
			return nil
		}
		if event.Key() == tcell.KeyF9 {
			// table of codeblocks to copy
			text := textView.GetText(false)
			cb := models.CodeBlockRE.FindAllString(text, -1)
			if len(cb) == 0 {
				showToast("notify", "no code blocks in chat")
				return nil
			}
			table := makeCodeBlockTable(cb)
			page := makeKeyedPage(table,
				fmt.Sprintf("code blocks (%d)", len(cb)),
				"[yellow]left/right[white]: pick an action | [yellow]Enter[white]: run it | [yellow]x[white]/[yellow]Esc[white]: close",
				3)
			pages.AddPage(codeBlockPage, page, true, true)
			return nil
		}
		if event.Key() == tcell.KeyF10 {
			cfg.SkipLLMResp = !cfg.SkipLLMResp
			updateStatusLine()
		}
		if event.Key() == tcell.KeyF11 {
			// toggle live conversation mode (auto-send speech, barge-in)
			if !cfg.STT_ENABLED {
				showToast("live mode", "STT is not enabled")
				return nil
			}
			toggleLiveMode()
			return nil
		}
		if event.Key() == tcell.KeyF12 {
			// help window cheatsheet
			// Update help text with current status before showing
			helpView.SetText(fmt.Sprintf(helpText, makeStatusLine()))
			pages.AddPage(helpPage, helpView, true, true)
			return nil
		}
		if event.Key() == tcell.KeyCtrlE {
			// export loaded chat into json file
			if err := exportChat(); err != nil {
				logger.Error("failed to export chat;", "error", err, "chat_name", activeChatName)
				return nil
			}
			showToast("exported chat", "chat: "+activeChatName+" was exported")
			return nil
		}
		if event.Key() == tcell.KeyCtrlP {
			propsTable := makePropsTable(defaultLCPProps)
			page := makeKeyedPage(propsTable,
				"llama.cpp completion props",
				"[yellow]up/down[white]: pick a prop | [yellow]Enter[white]: toggle a checkbox / "+
					"open the list / edit the value | rows that need another setting (TTS model, "+
					"proactive timings...) show up when it is on | "+
					"[yellow]x[white]/[yellow]Esc[white]: close (changes apply immediately)",
				4)
			pages.AddPage(propsPage, page, true, true)
			return nil
		}
		if event.Key() == tcell.KeyCtrlN {
			if botRespMode.Load() {
				showToast("error", "cannot fork while bot is responding")
				return nil
			}
			forkMode = true
			showForkBar()
			return nil
		}
		if event.Key() == tcell.KeyCtrlO {
			// open file picker
			filePicker := makeFilePicker()
			pages.AddPage(filePickerPage, filePicker, true, true)
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == 'p' && event.Modifiers()&tcell.ModAlt != 0 {
			// show images from current chat
			imgTable := makeImagesTable()
			if imgTable != nil {
				pages.AddPage(imagesPage, imgTable, true, true)
			}
			return nil
		}
		if event.Key() == tcell.KeyCtrlL {
			if isFullScreenPageActive() {
				return event
			}
			// Show model selection popup instead of rotating models
			showModelSelectionPopup()
			return nil
		}
		if event.Key() == tcell.KeyCtrlV {
			if isFullScreenPageActive() {
				return event
			}
			// Show API link selection popup instead of rotating APIs
			showAPILinkSelectionPopup()
			return nil
		}
		if event.Key() == tcell.KeyCtrlS {
			// switch sys prompt
			cards, err := initSysCards()
			if err != nil {
				logger.Error("failed to read sys dir", "error", err)
				showToast("error", "failed to read: "+cfg.SysDir)
				return nil
			}
			at := makeAgentTable(cards)
			page := makeKeyedPage(at,
				fmt.Sprintf("cards (%d) — writing as %s", len(cards), cfg.AssistantRole),
				"[yellow]left/right[white]: pick the action column | [yellow]Enter[white]: load the card, or + create a new one | "+
					"[yellow]x[white]/[yellow]Esc[white]: close",
				4)
			// load all chars
			pages.AddPage(agentPage, page, true, true)
			updateStatusLine()
			return nil
		}
		if event.Key() == tcell.KeyCtrlK {
			// add message from tools
			cfg.ToolUse = !cfg.ToolUse
			UpdateToolCapabilities()
			updateStatusLine()
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Rune() == '8' && event.Modifiers()&tcell.ModAlt != 0 {
			// show image - check for attached image first, then fall back to agent image
			if lastImg != "" {
				// Load the attached image
				file, err := os.Open(lastImg)
				if err != nil {
					logger.Error("failed to open attached image", "path", lastImg, "error", err)
					// Fall back to showing agent image
					if err := loadImage(); err != nil {
						logger.Warn("failed to load agent image", "error", err)
					}
				} else {
					defer file.Close()
					img, _, err := image.Decode(file)
					if err != nil {
						logger.Error("failed to decode attached image", "path", lastImg, "error", err)
						// Fall back to showing agent image
						if err := loadImage(); err != nil {
							logger.Warn("failed to load agent image", "error", err)
						}
					} else {
						imgView.SetImage(img)
					}
				}
			} else {
				// No attached image, show agent image as before
				if err := loadImage(); err != nil {
					logger.Warn("failed to load agent image", "error", err)
				}
			}
			pages.AddPage(imgPage, imgView, true, true)
			return nil
		}
		if event.Key() == tcell.KeyCtrlR && cfg.STT_ENABLED {
			if liveMode.Load() {
				showToast("live mode", "live mode is active — F11 to stop")
				return nil
			}
			if asr.IsRecording() {
				if sttTranscribing {
					return nil
				}
				sttTranscribing = true
				updateStatusLine()
				// Transcripts arrive asynchronously on the Utterances channel.
				if _, err := asr.StopRecording(); err != nil {
					logger.Error("stt error", "error", err)
					showToast("stt error", err.Error())
				}
				return nil
			}
			if sttTranscribing {
				return nil
			}
			if err := asr.StartRecording(); err != nil {
				logger.Error("failed to start recording user speech", "error", err)
				return nil
			}
			updateStatusLine()
			ch := asr.Utterances()
			errCh := asr.Errors()
			if ch != nil || errCh != nil {
				go func() {
					for ch != nil || errCh != nil {
						select {
						case text, ok := <-ch:
							if !ok {
								ch = nil
								continue
							}
							app.QueueUpdateDraw(func() {
								prevText := textArea.GetText()
								if prevText != "" && !strings.HasSuffix(prevText, "\n") {
									text = "\n" + text
								}
								textArea.SetText(prevText+text, true)
							})
						case err, ok := <-errCh:
							if !ok {
								errCh = nil
								continue
							}
							app.QueueUpdateDraw(func() {
								logger.Error("stt error", "error", err)
								showToast("stt error", err.Error())
							})
						}
					}
					app.QueueUpdateDraw(func() {
						sttTranscribing = false
						updateStatusLine()
					})
				}()
			}
		}
		// I need keybind for tts to shut up
		if event.Key() == tcell.KeyCtrlA && cfg.TTS_ENABLED {
			signalTTSDone()
		}
		if event.Key() == tcell.KeyRune && event.Rune() == '0' && event.Modifiers()&tcell.ModAlt != 0 && cfg.TTS_ENABLED {
			if idx := lastNonStampIndex(chatBody.Messages); idx >= 0 {
				// Stop any currently playing TTS first
				signalTTSDone()
				lastMsg := chatBody.Messages[idx]
				cleanedText := models.CleanText(lastMsg.GetText())
				if cleanedText != "" {
					ttsTextQueued(cleanedText)
					signalTTSFlush()
				}
			}
			return nil
		}
		if event.Key() == tcell.KeyCtrlW {
			// INFO: continue bot/text message
			// without new role
			if botRespMode.Load() || toolRunningMode.Load() {
				showToast("error", "cannot continue while bot is responding")
				return nil
			}
			idx, ok := resumeTargetIndex(chatBody.Messages)
			if !ok || idx < 1 {
				showToast("info", "no message to continue")
				return nil
			}
			lastRole := chatBody.Messages[idx].Role
			// go chatRound("", lastRole, textView, false, true)
			chatRoundChan <- &models.ChatRoundReq{Role: lastRole, Resume: true}
			return nil
		}
		if event.Key() == tcell.KeyCtrlQ {
			if isFullScreenPageActive() {
				return event
			}
			// Show user role selection popup instead of cycling through roles
			showUserRoleSelectionPopup()
			return nil
		}
		if event.Key() == tcell.KeyCtrlX {
			if isFullScreenPageActive() {
				return event
			}
			// Show bot role selection popup instead of cycling through roles
			showBotRoleSelectionPopup()
			return nil
		}
		// INFO: shutdown
		if event.Key() == tcell.KeyCtrlC {
			// While a shell-mode command is running, Ctrl+C cancels that
			// command instead of quitting gf-lt. Press it again once the
			// command has stopped to exit.
			if cancelShellCommand() {
				logger.Info("Ctrl+C: cancelled running shell command")
				return nil
			}
			logger.Info("caught Ctrl+C via tcell event")
			go func() {
				destroyChatOverlay()
				if err := tools.PwShutDown(); err != nil {
					logger.Error("shutdown failed", "err", err)
				}
				app.Stop()
			}()
			return nil // swallow the event
		}
		if event.Key() == tcell.KeyCtrlG {
			// cfg.RAGDir is the directory with files to use with RAG
			// rag load
			// menu of the text files from defined rag directory
			files, err := os.ReadDir(cfg.RAGDir)
			if err != nil {
				// Check if the error is because the directory doesn't exist
				if os.IsNotExist(err) {
					// Create the RAG directory if it doesn't exist
					if mkdirErr := os.MkdirAll(cfg.RAGDir, 0755); mkdirErr != nil {
						logger.Error("failed to create RAG directory", "dir", cfg.RAGDir, "error", mkdirErr)
						showToast("failed to create RAG directory", mkdirErr.Error())
						return nil
					}
					// Now try to read the directory again after creating it
					files, err = os.ReadDir(cfg.RAGDir)
					if err != nil {
						logger.Error("failed to read dir after creating it", "dir", cfg.RAGDir, "error", err)
						showToast("failed to read RAG directory", err.Error())
						return nil
					}
				} else {
					// Other error (permissions, etc.)
					logger.Error("failed to read dir", "dir", cfg.RAGDir, "error", err)
					showToast("failed to open RAG files dir", err.Error())
					return nil
				}
			}
			// Get files from ragdir
			fileList := []string{}
			for _, f := range files {
				if f.IsDir() {
					continue
				}
				fileList = append(fileList, f.Name())
			}
			// Get loaded files from vector DB
			loadedFiles, err := ragger.ListLoaded()
			if err != nil {
				logger.Error("failed to list loaded RAG files", "error", err)
				loadedFiles = []string{} // Continue with empty list on error
			}
			chatRAGTable := makeRAGTable(fileList, loadedFiles)
			pages.AddPage(RAGPage, chatRAGTable, true, true)
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Modifiers() == tcell.ModAlt && event.Rune() == '1' {
			// Toggle shell mode: when enabled, commands are executed locally instead of sent to LLM
			toggleShellMode()
			return nil
		}
		if event.Key() == tcell.KeyRune && event.Modifiers() == tcell.ModAlt && event.Rune() == '9' {
			// Warm up (load) the currently selected model
			go warmUpModel()
			showToast("model warmup", "loading model: "+chatBody.Model)
			return nil
		}
		// A fullscreen toast covers everything: Esc dismisses it instead of sending
		// a message the user cannot see going out.
		if event.Key() == tcell.KeyEscape {
			if name := frontToastName(); name != "" {
				pages.RemovePage(name)
				return nil
			}
		}
		// Esc belongs to the open page (chat table, help, file picker, popup): each
		// of them closes itself with it. Falling through to the send-message
		// binding below would post the input box contents — or pop the "empty
		// message?" confirm — from behind the page you are looking at.
		if event.Key() == tcell.KeyEscape && pageOwnsKeys() {
			return event
		}
		// cannot send msg in editMode or botRespMode
		if event.Key() == tcell.KeyEscape && !editMode && !botRespMode.Load() {
			if shellMode {
				cmdText := shellInput.GetText()
				if cmdText == "" || executeCommandAndDisplay(cmdText) {
					shellInput.SetText("")
				}
				return nil
			}
			msgText := textArea.GetText()
			nl := "\n\n" // keep empty lines between messages
			prevText := textView.GetText(true)
			persona := cfg.UserRole
			// strings.LastIndex()
			// newline is not needed is prev msg ends with one
			if strings.HasSuffix(prevText, nl) {
				nl = ""
			} else if strings.HasSuffix(prevText, "\n") {
				nl = "\n" // only one newline, add another
			}
			if msgText != "" {
				// as what char user sends msg?
				if cfg.WriteNextMsgAs != "" {
					persona = cfg.WriteNextMsgAs
				}
				// check if plain text
				if !injectRole {
					matches := models.RoleRE.FindStringSubmatch(msgText)
					if len(matches) > 1 {
						persona = matches[1]
						msgText = strings.TrimLeft(msgText[len(matches[0]):], " ")
					}
				}
				// add user icon before user msg
				fmt.Fprintf(textView, "%s[-:-:b](%d) <%s>: [-:-:-]\n%s\n",
					nl, nextConversationalIndex(), persona, msgText)
				textArea.SetText("", true)
				if cfg.AutoScrollEnabled {
					textView.ScrollToEnd()
				}
				colorText()
			} else {
				go func() {
					resultCh := make(chan bool, 1)
					setConfirmResultTarget(resultCh)
					app.QueueUpdateDraw(func() {
						pages.AddPage(confirmPageName, confirmModal, true, true)
					})
					approved := <-resultCh
					clearConfirmResultTarget(resultCh)
					if !approved {
						return
					}
					app.QueueUpdateDraw(func() {
						persona := cfg.UserRole
						nl := "\n\n"
						prevText := textView.GetText(true)
						if strings.HasSuffix(prevText, nl) {
							nl = ""
						} else if strings.HasSuffix(prevText, "\n") {
							nl = "\n"
						}
						fmt.Fprintf(textView, "%s[-:-:b](%d) <%s>: [-:-:-]\n\n",
							nl, nextConversationalIndex(), persona)
						textArea.SetText("", true)
						if cfg.AutoScrollEnabled {
							textView.ScrollToEnd()
						}
						colorText()
						chatRoundChan <- &models.ChatRoundReq{Role: persona, UserMsg: ""}
					})
				}()
				return nil
			}
			// go chatRound(msgText, persona, textView, false, false)
			chatRoundChan <- &models.ChatRoundReq{Role: persona, UserMsg: msgText}
			return nil
		}
		if event.Key() == tcell.KeyTab && !shellMode {
			if app.GetFocus() == textArea {
				showTextAreaFileCompletionPopup()
			}
			return nil
		}
		if event.Key() == tcell.KeyCtrlUnderscore { // Ctrl+/ (Ctrl+^ / Ctrl+6 also available via KeyCtrlCarat)
			if botRespMode.Load() {
				return nil
			}
			var idx int
			if editMode {
				idx = selectedIndex
			} else {
				found := false
				for i := len(chatBody.Messages) - 1; i >= 0; i-- {
					if len(chatBody.Messages[i].ToolCalls) > 0 {
						idx = i
						found = true
						break
					}
				}
				if !found {
					showToast("info", "no tool calls to execute")
					return nil
				}
			}
			if editMode {
				editedMsg := editArea.GetText()
				if editedMsg != "" {
					chatBody.Messages[selectedIndex].SetText(editedMsg)
				}
				tcText := toolCallEditArea.GetText()
				if tcText != "" && tcText != "[multiple tool calls — not editable]" {
					var tc models.ToolCall
					if err := json.Unmarshal([]byte(tcText), &tc); err == nil && tc.FuncCall.Name != "" {
						if tc.ID == "" {
							tc.ID = fmt.Sprintf("call_edit_%d", time.Now().UnixMilli())
						}
						chatBody.Messages[selectedIndex].ToolCalls = []models.ToolCall{tc}
					}
				}
				textView.SetText(chatToText(chatBody.Messages, cfg.ShowSys))
				pages.RemovePage(editMsgPage)
				editMode = false
			}
			go executeSingleToolCall(idx)
			return nil
		}
		if event.Key() == tcell.KeyPgUp || event.Key() == tcell.KeyPgDn {
			if editMode {
				currentF := app.GetFocus()
				if currentF == editArea {
					app.SetFocus(toolCallEditArea)
				} else if currentF == toolCallEditArea {
					app.SetFocus(editArea)
				}
				return nil
			}
			currentF := app.GetFocus()
			app.SetFocus(focusSwitcher[currentF])
			return nil
		}
		if isASCII(string(event.Rune())) && !botRespMode.Load() {
			return event
		}
		return event
	})
	if ueberzugAvailable {
		go startOverlayTicker()
	}
	go startOverlayTicker()
	go startTAResizeTicker()
	go startSpinner()
}

func startOverlayTicker() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		app.QueueUpdateDraw(func() {
			updateImageOverlay()
		})
	}
}

// textAreaContentLines returns the number of visual rows the text currently in
// textArea occupies, taking soft wrapping into account.
// taResizeDirty marks the input layout as stale: set by a text change, a
// cursor move, or a clipboard paste, consumed by the resize ticker.
var taResizeDirty atomic.Bool

// taLastResizeLen is the text length seen by the last scheduleTextAreaResize
// call, used to tell a keystroke from a bulk paste.
var taLastResizeLen int

// taImmediateResizeDelta is how much the input may grow and still be re-laid out
// in the same frame. Ordinary typing stays well under it, so the box keeps
// growing as the cursor reaches the bottom edge (the reason this is not simply
// left to the ticker).
const taImmediateResizeDelta = 256

// clipboardReadInFlight keeps repeated Insert presses from spawning a pile of
// clipboard readers.
var clipboardReadInFlight atomic.Bool

// scheduleTextAreaResize sizes the input box to its content without doing a
// full relayout per character.
//
// A paste that arrives as individual key events (a terminal without bracketed
// paste, or Shift+Insert on one that streams it) is one text change per rune,
// and resizeTextArea() measures every line of the whole buffer - quadratic in
// the paste size, which is what a paste-freeze is made of. Small edits relayout
// immediately, bulk changes are folded into the next ticker pass.
func scheduleTextAreaResize() {
	if textArea == nil {
		return
	}
	n := len(textArea.GetText())
	delta := n - taLastResizeLen
	taLastResizeLen = n
	if delta < 0 || delta > taImmediateResizeDelta {
		taResizeDirty.Store(true)
		return
	}
	resizeTextArea()
}

// pasteFromClipboardAsync reads the clipboard off the tview event goroutine.
//
// readFromClipboard shells out to xclip/wl-paste, which block until the
// selection owner answers - and that owner can be a dying app or a Wayland
// client behind XWayland. Waiting for it on the event goroutine means no
// redraw and no key handling for as long as it takes, which looks exactly like
// a frozen TUI.
func pasteFromClipboardAsync() {
	if !clipboardReadInFlight.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer clipboardReadInFlight.Store(false)
		text, err := readFromClipboard()
		if err != nil {
			if logger != nil {
				logger.Error("failed to read clipboard", "error", err)
			}
			return
		}
		const maxPaste = 100000
		if len(text) > maxPaste {
			text = truncateToRuneBoundary(text, maxPaste)
			showToast("paste truncated", "pasted text exceeded 100KB limit")
		}
		if app == nil || textArea == nil {
			return
		}
		app.QueueUpdateDraw(func() {
			textArea.SetText(textArea.GetText()+text, true)
		})
	}()
}

// truncateToRuneBoundary cuts s to at most max bytes without splitting a UTF-8
// sequence, so a truncated paste does not render as replacement characters.
func truncateToRuneBoundary(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

func textAreaContentLines() int {
	_, _, width, _ := textArea.GetInnerRect()
	if width <= 0 {
		// The widget has not been drawn yet, assume a sane default.
		width = 80
	}
	lines := 0
	for _, line := range strings.Split(textArea.GetText(), "\n") {
		w := uniseg.StringWidth(line)
		n := 1
		if w > width {
			n = (w + width - 1) / width
		}
		lines += n
	}
	if lines < 1 {
		lines = 1
	}
	return lines
}

// resizeTextArea grows/shrinks the bottom flex so the whole input text (plus
// its border) is visible. It returns true when the size actually changed.
// Must be called from the tview main goroutine.
func resizeTextArea() bool {
	if flex == nil || bottomFlex == nil || textArea == nil {
		return false // Called before initTUI finished (or after teardown).
	}
	// Content rows plus two border rows. Keep room for the 2-line placeholder.
	want := textAreaContentLines() + 2
	if want < 4 {
		want = 4
	}
	// Never let the input eat the whole chat view.
	clamped := false
	if _, _, _, screenH := flex.GetInnerRect(); screenH > 0 && want > screenH-4 {
		want = screenH - 4
		clamped = true
	}
	changed := false
	if want != bottomFlexSize {
		bottomFlexSize = want
		flex.ResizeItem(bottomFlex, bottomFlexSize, 0)
		changed = true
	}
	// tview's TextArea scrolls itself down when the cursor drops below its
	// bottom row. Here the box grows to fit the text, but that growth lags
	// behind the keystroke by a tick, so the TextArea scrolls the first line
	// out of view and then keeps the stale offset even once the box is tall
	// enough again. When all the text fits, pin the view to the top; the
	// offset must be left alone only in the clamped case, where the internal
	// scroll is what keeps the cursor visible.
	if !clamped {
		if row, column := textArea.GetOffset(); row != 0 || column != 0 {
			textArea.SetOffset(0, 0)
			changed = true
		}
	}
	return changed
}

func startTAResizeTicker() {
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		// Draw, don't just resize: fixing the scroll offset only has an effect
		// once the widget is drawn again. Only do it when a change or a cursor
		// move was recorded - an unconditional redraw every 300ms re-lays out
		// the whole transcript for nothing.
		if !taResizeDirty.Swap(false) {
			continue
		}
		app.QueueUpdateDraw(func() {
			resizeTextArea()
		})
	}
}

func updateEditImageInfo() {
	if editImageInfoView == nil {
		return
	}
	if selectedIndex < 0 || selectedIndex >= len(chatBody.Messages) {
		editImageInfoView.SetText("")
		return
	}
	m := &chatBody.Messages[selectedIndex]
	if !m.HasContentParts {
		editImageInfoView.SetText("[gray](no images attached — Ctrl+O: add, Ctrl+W: remove last)[-]")
		return
	}
	var images []string
	for _, part := range m.ContentParts {
		switch p := part.(type) {
		case models.ImageContentPart:
			displayPath := p.Path
			if displayPath == "" {
				displayPath = "image (data-only, no file path)"
			} else {
				displayPath = extractDisplayPath(displayPath, cfg.FilePickerDir)
			}
			images = append(images, displayPath)
		case map[string]any:
			if t, ok := p["type"]; ok && t == "image_url" {
				displayPath := ""
				if pathVal, ok := p["path"]; ok {
					if pathStr, ok := pathVal.(string); ok {
						displayPath = pathStr
					}
				}
				if displayPath == "" {
					displayPath = "image (data-only, no file path)"
				} else {
					displayPath = extractDisplayPath(displayPath, cfg.FilePickerDir)
				}
				images = append(images, displayPath)
			}
		}
	}
	if len(images) == 0 {
		editImageInfoView.SetText("[gray](no images attached — Ctrl+O: add, Ctrl+W: remove last)[-]")
		return
	}
	var sb strings.Builder
	for i, imgPath := range images {
		fmt.Fprintf(&sb, "[orange::i][%d] %s[-:-:-]\n", i+1, imgPath)
	}
	fmt.Fprintf(&sb, "\n[gray]%d image(s) — Ctrl+O: add, Ctrl+W: remove last[-]", len(images))
	editImageInfoView.SetText(sb.String())
}
