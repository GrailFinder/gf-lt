package main

import (
	"strings"
	"testing"
	"time"

	"gf-lt/config"
	"gf-lt/models"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

func TestNotifyFinalResponse(t *testing.T) {
	oldCfg, oldNotify := cfg, notifySendFunc
	t.Cleanup(func() {
		cfg, notifySendFunc = oldCfg, oldNotify
	})
	cfg = &config.Config{UseNotifySend: true}

	var topics, messages []string
	notifySendFunc = func(topic, message string) error {
		topics = append(topics, topic)
		messages = append(messages, message)
		return nil
	}

	notifyFinalResponse("<think>secret plan</think>Hello\n\n  world ")
	if len(messages) != 1 {
		t.Fatalf("notifications = %d, want 1", len(messages))
	}
	if topics[0] != "response complete" || messages[0] != "Hello world" {
		t.Fatalf("notification = %q / %q, want response complete / Hello world", topics[0], messages[0])
	}

	// A thinking-only response still notifies that the turn ended.
	notifyFinalResponse("<think>just a plan</think>")
	if len(messages) != 2 || messages[1] != "response complete" {
		t.Fatalf("thinking-only notification = %v, want fallback message", messages)
	}
}

func TestMakeStatusLineHidesCompletionControlsInChatMode(t *testing.T) {
	origCfg, origBody, origChat := cfg, chatBody, activeChatName
	defer func() {
		cfg, chatBody, activeChatName = origCfg, origBody, origChat
	}()
	activeChatName = "test"
	cfg = &config.Config{
		UserRole:      "user",
		AssistantRole: "assistant",
		ToolUse:       true,
	}
	chatBody = &models.ChatBody{Model: "test-model"}

	cfg.CurrentAPI = "http://localhost:8080/v1/chat/completions"
	status := makeStatusLine()
	for _, hidden := range []string{"skip LLM resp", "writing as", "bot will write as"} {
		if strings.Contains(status, hidden) {
			t.Errorf("chat mode status line should not contain %q:\n%s", hidden, status)
		}
	}
	if !strings.Contains(status, "API:") {
		t.Errorf("chat mode status line missing API field:\n%s", status)
	}

	cfg.CurrentAPI = "http://localhost:8080/completion"
	status = makeStatusLine()
	for _, shown := range []string{"skip LLM resp", "writing as", "bot will write as"} {
		if !strings.Contains(status, shown) {
			t.Errorf("completion mode status line should contain %q:\n%s", shown, status)
		}
	}
}

func TestRollReqToRollResultRejectsInvalidMax(t *testing.T) {
	for _, in := range []string{"/roll 0", "/roll -1", "/roll", "/roll abc"} {
		if got := rollReqToRollResult(in); got != "" {
			t.Errorf("rollReqToRollResult(%q) = %q, want empty result", in, got)
		}
	}
}

func TestRollReqToRollResultOneSidedDie(t *testing.T) {
	if got, want := rollReqToRollResult("/roll 1"), "roll of 1; result is 1"; got != want {
		t.Errorf("rollReqToRollResult(/roll 1) = %q, want %q", got, want)
	}
}

// TestModalCentersItem pins the geometry all popups share: the item sits in the
// middle of the page at exactly the size it asked for.
func TestModalCentersItem(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatalf("simulation screen: %v", err)
	}
	defer screen.Fini()
	screen.SetSize(100, 30)

	for _, tc := range []struct {
		name          string
		width, height int
		wantX, wantY  int
	}{
		{"list popup", 80, 20, 10, 5},
		{"input popup", 30, 1, 35, 14},
		{"new card form", 100, 26, 0, 2},
	} {
		item := tview.NewBox()
		page := modal(item, tc.width, tc.height)
		page.SetRect(0, 0, 100, 30) // what tview.Pages does with a page
		page.Draw(screen)
		x, y, w, h := item.GetRect()
		if x != tc.wantX || y != tc.wantY || w != tc.width || h != tc.height {
			t.Errorf("%s: got %dx%d at %d,%d, want %dx%d at %d,%d",
				tc.name, w, h, x, y, tc.width, tc.height, tc.wantX, tc.wantY)
		}
	}
}

func setupShellTest(t *testing.T) {
	t.Helper()
	oldTV, oldCfg, oldBody := textView, cfg, chatBody
	oldDir, oldHist, oldPos := shellDir, shellHistory, shellHistoryPos
	oldApp, oldFlex, oldNotif, oldStatus := app, flex, notificationWidget, statusLineWidget
	oldRunning := shellRunning.Load()
	t.Cleanup(func() {
		cancelShellCommand()
		deadline := time.Now().Add(5 * time.Second)
		for shellRunning.Load() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		textView, cfg, chatBody = oldTV, oldCfg, oldBody
		shellDir, shellHistory, shellHistoryPos = oldDir, oldHist, oldPos
		app, flex, notificationWidget, statusLineWidget = oldApp, oldFlex, oldNotif, oldStatus
		shellRunning.Store(oldRunning)
	})
	cfg = &config.Config{ToolRole: "tool", AutoScrollEnabled: false}
	textView = tview.NewTextView().SetDynamicColors(true)
	textView.SetRect(0, 0, 80, 20)
	chatBody = &models.ChatBody{}
	shellDir = t.TempDir()
	shellHistory = nil
	shellHistoryPos = -1
	app, flex, notificationWidget, statusLineWidget = nil, nil, nil, nil
}

func waitShellIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for shellRunning.Load() {
		if time.Now().After(deadline) {
			t.Fatal("shell command did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestShellModeCommandRunsInBackground covers the frozen-UI bug: executing a
// shell-mode command used to call CombinedOutput inside the tview event
// callback, so the interface stopped redrawing and accepting keys until the
// command exited. Submission must return immediately and stream output as it
// arrives.
func TestShellModeCommandRunsInBackground(t *testing.T) {
	setupShellTest(t)

	cmd := "printf 'hello\\n'; sleep 0.2"
	start := time.Now()
	if !executeCommandAndDisplay(cmd) {
		t.Fatal("command was not accepted")
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("executeCommandAndDisplay blocked for %s, want immediate return", elapsed)
	}
	// The prompt is busy: a second submission is rejected and does not start.
	if executeCommandAndDisplay("echo should-not-run") {
		t.Error("second shell command should be rejected while one is running")
	}

	waitShellIdle(t)

	transcript := textView.GetText(true)
	if !strings.Contains(transcript, "hello") {
		t.Errorf("transcript missing streamed output: %q", transcript)
	}
	if strings.Contains(transcript, "should-not-run") {
		t.Errorf("rejected command must not appear in transcript: %q", transcript)
	}
	if len(chatBody.Messages) != 1 || !strings.Contains(chatBody.Messages[0].Content, "hello") {
		t.Errorf("chat messages = %+v, want one command message with output", chatBody.Messages)
	}
	if len(shellHistory) != 1 || shellHistory[0] != cmd {
		t.Errorf("shellHistory = %q, want %q", shellHistory, cmd)
	}
}

func TestShellModeCommandCanBeCancelled(t *testing.T) {
	setupShellTest(t)

	if !executeCommandAndDisplay("sleep 30") {
		t.Fatal("command was not accepted")
	}
	if !shellRunning.Load() {
		t.Fatal("command should be marked running immediately after submission")
	}
	if !cancelShellCommand() {
		t.Fatal("cancelShellCommand reported no running command")
	}
	waitShellIdle(t)

	if got := textView.GetText(true); !strings.Contains(got, "cancelled") {
		t.Errorf("transcript should record cancellation, got %q", got)
	}
}
