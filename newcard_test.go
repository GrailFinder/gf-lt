package main

import (
	"gf-lt/config"
	"gf-lt/models"
	"gf-lt/pngmeta"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

func TestCardFileName(t *testing.T) {
	tests := []struct {
		role string
		want string
	}{
		{"Gemma-chan", "gemma-chan.json"},
		{"My Char", "my_char.json"},
		{"a/b:c", "a_b_c.json"},
		{"  ", "new_card.json"},
	}
	for _, tt := range tests {
		if got := cardFileName(tt.role); got != tt.want {
			t.Errorf("cardFileName(%q) = %q, want %q", tt.role, got, tt.want)
		}
	}
}

func TestCreateCardFile(t *testing.T) {
	oldCfg, oldSysMap, oldRoleToID := cfg, sysMap, roleToID
	t.Cleanup(func() {
		cfg, sysMap, roleToID = oldCfg, oldSysMap, oldRoleToID
	})
	dir := t.TempDir()
	cfg = &config.Config{SysDir: dir, UserRole: "user"}
	sysMap = map[string]*models.CharCard{}
	roleToID = map[string]string{}

	cc, err := createCardFile("Test Char", "You are {{char}}, talking to {{user}}.", "Hi {{user}}!")
	if err != nil {
		t.Fatalf("createCardFile: %v", err)
	}
	if cc.Role != "Test Char" {
		t.Errorf("role = %q", cc.Role)
	}
	if want := "You are Test Char, talking to user."; cc.SysPrompt != want {
		t.Errorf("SysPrompt = %q, want %q", cc.SysPrompt, want)
	}
	if cc.FirstMsg != "Hi user!" {
		t.Errorf("FirstMsg = %q", cc.FirstMsg)
	}
	if cc.ID != models.ComputeCardID("Test Char", cc.FilePath) {
		t.Errorf("ID = %q, does not match role+filepath", cc.ID)
	}
	if filepath.Base(cc.FilePath) != "test_char.json" {
		t.Errorf("FilePath = %q", cc.FilePath)
	}
	if _, err := os.Stat(cc.FilePath); err != nil {
		t.Errorf("card file not written: %v", err)
	}
	if sysMap[cc.ID] != cc || roleToID["Test Char"] != cc.ID {
		t.Errorf("card was not registered in sysMap/roleToID")
	}

	// A second card with the same name must not overwrite the first.
	if _, err := createCardFile("Test Char", "other", ""); err == nil {
		t.Error("expected duplicate card error")
	}
	if _, err := createCardFile("", "prompt", ""); err == nil {
		t.Error("expected empty name error")
	}
	if _, err := createCardFile("No Prompt", "  ", ""); err == nil {
		t.Error("expected empty sysprompt error")
	}
}

func TestNewCardFormNavigation(t *testing.T) {
	var cancelled bool
	form := tview.NewForm().
		AddInputField("Char name", "", 40, nil, nil).
		AddTextArea("System prompt", "", 0, 8, 0, nil).
		AddTextArea("First message (optional)", "", 0, 5, 0, nil).
		AddButton("create", func() {}).
		AddButton("cancel", func() {})
	form.SetCancelFunc(func() { cancelled = true })

	press := func(key tcell.Key) {
		fi, bi := form.GetFocusedItemIndex()
		var p tview.Primitive
		switch {
		case fi >= 0:
			p = form.GetFormItem(fi)
		case bi >= 0:
			p = form.GetButton(bi)
		default:
			t.Fatal("no form item or button has focus")
		}
		p.InputHandler()(tcell.NewEventKey(key, 0, tcell.ModNone), func(tview.Primitive) {})
	}

	var focus func(p tview.Primitive)
	focus = func(p tview.Primitive) { p.Focus(focus) }
	form.Focus(focus)
	if !form.GetFormItem(0).HasFocus() {
		t.Fatal("first item should have focus")
	}
	// Tab must move focus through the text areas and then to the buttons,
	// instead of inserting a tab character.
	press(tcell.KeyTab)
	if !form.GetFormItem(1).HasFocus() {
		t.Fatal("Tab should focus the system prompt text area")
	}
	press(tcell.KeyTab)
	if !form.GetFormItem(2).HasFocus() {
		t.Fatal("Tab should focus the first message text area")
	}
	press(tcell.KeyTab)
	if !form.GetButton(0).HasFocus() {
		t.Fatal("Tab should focus the create button")
	}
	press(tcell.KeyBacktab)
	if !form.GetFormItem(2).HasFocus() {
		t.Fatal("Backtab should focus the previous text area")
	}

	// Esc in a form item must cancel, not insert/forward anything.
	press(tcell.KeyEscape)
	if !cancelled {
		t.Fatal("Esc should call the form cancel func")
	}
}

func TestFormKeyCapture(t *testing.T) {
	var submitted, cancelled bool
	capture := formKeyCapture(
		func() { submitted = true },
		func() { cancelled = true },
		func() *tcell.EventKey { return tcell.NewEventKey(tcell.KeyCtrlV, 0, tcell.ModNone) },
	)

	if ev := capture(tcell.NewEventKey(tcell.KeyCtrlS, 0, tcell.ModNone)); ev != nil || !submitted {
		t.Error("Ctrl+S should submit and consume the event")
	}
	if ev := capture(tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone)); ev != nil || !cancelled {
		t.Error("Esc should cancel and consume the event")
	}
	ev := capture(tcell.NewEventKey(tcell.KeyInsert, 0, tcell.ModNone))
	if ev == nil || ev.Key() != tcell.KeyCtrlV {
		t.Errorf("Insert should be turned into Ctrl+V, got %v", ev)
	}
	// Tab must be left to the form so it can move focus.
	if ev := capture(tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone)); ev == nil || ev.Key() != tcell.KeyTab {
		t.Error("Tab should be passed through")
	}
}

func TestTextAreaPastesClipboardAtCursor(t *testing.T) {
	area := tview.NewTextArea()
	area.SetClipboard(nil, func() string { return "pasted" })
	area.SetText("hello ", true)
	// This is what the form's Insert shortcut forwards to the text area.
	area.InputHandler()(tcell.NewEventKey(tcell.KeyCtrlV, 0, tcell.ModNone), func(tview.Primitive) {})
	if got := area.GetText(); got != "hello pasted" {
		t.Errorf("text after paste = %q, want %q", got, "hello pasted")
	}
}

func TestWriteCardFileJSON(t *testing.T) {
	dir := t.TempDir()
	fpath := filepath.Join(dir, "test_char.json")
	cc := &models.CharCard{
		ID:         models.ComputeCardID("Test Char", fpath),
		Role:       "Test Char",
		SysPrompt:  "You are Test Char, talking to user.",
		FirstMsg:   "Hi user!",
		FilePath:   fpath,
		Characters: []string{"Test Char", "user"},
	}
	if err := pngmeta.WriteCardJson(cc, fpath); err != nil {
		t.Fatalf("initial WriteCardJson: %v", err)
	}

	// This is what "update card" does after taking the messages from the chat.
	cc.SysPrompt = "You are Test Char, talking to user."
	cc.FirstMsg = "Hi user!"
	if err := writeCardFile(cc, "user"); err != nil {
		t.Fatalf("writeCardFile(json): %v", err)
	}

	raw, err := os.ReadFile(fpath)
	if err != nil {
		t.Fatalf("read card: %v", err)
	}
	if !strings.Contains(string(raw), "{{char}}") || !strings.Contains(string(raw), "{{user}}") {
		t.Errorf("json card should keep placeholders, got:\n%s", raw)
	}

	got, err := pngmeta.ReadCardJson(fpath, "user")
	if err != nil {
		t.Fatalf("ReadCardJson: %v", err)
	}
	if got.SysPrompt != cc.SysPrompt {
		t.Errorf("SysPrompt round-trip = %q, want %q", got.SysPrompt, cc.SysPrompt)
	}
	if got.FirstMsg != cc.FirstMsg {
		t.Errorf("FirstMsg round-trip = %q, want %q", got.FirstMsg, cc.FirstMsg)
	}
}
