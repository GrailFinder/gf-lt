package main

import (
	"strings"
	"testing"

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
