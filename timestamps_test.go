package main

import (
	"encoding/json"
	"strings"
	"testing"

	"gf-lt/config"
	"gf-lt/models"
)

func withTimestampTestState(t *testing.T, mode string) {
	t.Helper()
	oldCfg, oldBody := cfg, chatBody
	cfg = &config.Config{
		UserRole:        "user",
		ToolRole:        "tool",
		AssistantRole:   "assistant",
		TimestampMode:   mode,
		TimestampFormat: "[2006-01-02 15:04]",
	}
	chatBody = &models.ChatBody{}
	t.Cleanup(func() {
		cfg = oldCfg
		chatBody = oldBody
	})
}

func TestAppendChatMessageTimestampModes(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		withTimestampTestState(t, TimestampBefore)
		appendChatMessage(models.RoleMsg{Role: "user", Content: "hello"}, true)

		if len(chatBody.Messages) != 2 {
			t.Fatalf("got %d messages, want 2", len(chatBody.Messages))
		}
		if !chatBody.Messages[0].IsTimeStamp || chatBody.Messages[0].Role != "tool" {
			t.Fatalf("expected leading tool timestamp, got %+v", chatBody.Messages[0])
		}
		if chatBody.Messages[1].Content != "hello" {
			t.Fatalf("message not appended after stamp: %+v", chatBody.Messages[1])
		}
	})

	t.Run("after", func(t *testing.T) {
		withTimestampTestState(t, TimestampAfter)
		appendChatMessage(models.RoleMsg{Role: "user", Content: "hello"}, true)

		if len(chatBody.Messages) != 2 {
			t.Fatalf("got %d messages, want 2", len(chatBody.Messages))
		}
		if chatBody.Messages[0].Content != "hello" {
			t.Fatalf("message not first: %+v", chatBody.Messages[0])
		}
		if !chatBody.Messages[1].IsTimeStamp || chatBody.Messages[1].Role != "tool" {
			t.Fatalf("expected trailing tool timestamp, got %+v", chatBody.Messages[1])
		}
	})

	t.Run("off", func(t *testing.T) {
		withTimestampTestState(t, TimestampOff)
		appendChatMessage(models.RoleMsg{Role: "user", Content: "hello"}, true)

		if len(chatBody.Messages) != 1 || chatBody.Messages[0].IsTimeStamp {
			t.Fatalf("timestamp inserted while off: %+v", chatBody.Messages)
		}
	})

	t.Run("tool messages are not stamped", func(t *testing.T) {
		withTimestampTestState(t, TimestampBefore)
		appendChatMessage(models.RoleMsg{Role: "tool", Content: "result"}, true)

		if len(chatBody.Messages) != 1 || chatBody.Messages[0].IsTimeStamp {
			t.Fatalf("tool message was stamped: %+v", chatBody.Messages)
		}
	})
}

func TestTimestampMessageJSONRoundTrip(t *testing.T) {
	original := models.RoleMsg{Role: "tool", Content: "[2026-11-09 14:33]", IsTimeStamp: true}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var got models.RoleMsg
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !got.IsTimeStamp || got.Content != original.Content || got.Role != original.Role {
		t.Fatalf("round trip lost timestamp marker: %s -> %+v", data, got)
	}
	if cp := original.Copy(); !cp.IsTimeStamp {
		t.Fatal("Copy dropped IsTimeStamp")
	}
}

func TestOnChatLoadedPreservesMessageStamps(t *testing.T) {
	withTimestampTestState(t, TimestampAfter)
	messages := []models.RoleMsg{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
		{Role: "tool", Content: "[2026-11-09 14:33]", IsTimeStamp: true},
	}
	got := onChatLoaded(messages)
	if len(got) != 3 {
		t.Fatalf("general timestamp was cleaned up: %+v", got)
	}
	if !got[2].IsTimeStamp || got[2].Role != "tool" {
		t.Fatalf("trailing general timestamp not preserved: %+v", got[2])
	}
}

func TestOnChatLoadedDropsLegacyTrailingNudgeStamp(t *testing.T) {
	withTimestampTestState(t, TimestampOff)
	messages := []models.RoleMsg{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
		{Role: "tool", Content: "[2026-11-09 14:33]"},
	}
	got := onChatLoaded(messages)
	if len(got) != 2 {
		t.Fatalf("legacy trailing nudge stamp should be dropped, got %+v", got)
	}
}

func TestResumeTargetRejectsToolResponse(t *testing.T) {
	withTimestampTestState(t, TimestampOff)
	msgs := []models.RoleMsg{
		{Role: "system", Content: "sys"},
		{Role: "assistant", Content: "calling"},
		{Role: "tool", Content: "result"},
		{Role: "tool", Content: "[2026-11-09 14:33]", IsTimeStamp: true},
	}
	if idx, ok := resumeTargetIndex(msgs); ok || idx != 2 {
		t.Fatalf("resumeTargetIndex(tool response) = (%d, %v), want (2, false)", idx, ok)
	}
	if idx, ok := resumeTargetIndex(msgs[:2]); !ok || idx != 1 {
		t.Fatalf("resumeTargetIndex(assistant) = (%d, %v), want (1, true)", idx, ok)
	}
}

func TestLastNonStampIndex(t *testing.T) {
	msgs := []models.RoleMsg{
		{Role: "user", Content: "hi"},
		{Role: "tool", Content: "[2026-11-09 14:33]", IsTimeStamp: true},
		{Role: "assistant", Content: "hello"},
		{Role: "tool", Content: "[2026-11-09 14:34]", IsTimeStamp: true},
	}
	if got := lastNonStampIndex(msgs); got != 2 {
		t.Fatalf("lastNonStampIndex = %d, want 2", got)
	}
	if got := lastNonStampIndex(msgs[:2]); got != 0 {
		t.Fatalf("lastNonStampIndex with trailing stamp = %d, want 0", got)
	}
	onlyStamps := []models.RoleMsg{{Role: "tool", Content: "[x]", IsTimeStamp: true}}
	if got := lastNonStampIndex(onlyStamps); got != -1 {
		t.Fatalf("lastNonStampIndex of stamps-only = %d, want -1", got)
	}
}

func TestChatToTextSliceShowsTimestampWithToolsCollapsed(t *testing.T) {
	withTimestampTestState(t, TimestampAfter)
	old := toolModeShown.Load()
	toolModeShown.Store(false)
	t.Cleanup(func() { toolModeShown.Store(old) })

	msgs := []models.RoleMsg{
		{Role: "user", Content: "hi"},
		{Role: "tool", Content: "[2026-11-09 14:33]", IsTimeStamp: true},
		{Role: "assistant", Content: "hello"},
	}
	got := strings.Join(chatToTextSlice(msgs, false), "\n")
	if !strings.Contains(got, "[2026-11-09 14:33]") {
		t.Fatalf("timestamp marker hidden with tools collapsed: %q", got)
	}
	if strings.Contains(got, "tool calls and responses") {
		t.Fatalf("timestamp marker counted as a tool block: %q", got)
	}
}

func TestPopConversationUnitRemovesAssociatedStamps(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		withTimestampTestState(t, TimestampBefore)
		chatBody.Messages = []models.RoleMsg{
			{Role: "user", Content: "hi"},
			{Role: "tool", Content: "[2026-11-09 14:33]", IsTimeStamp: true},
			{Role: "assistant", Content: "hello"},
		}
		if !popConversationUnit() {
			t.Fatal("pop failed")
		}
		if len(chatBody.Messages) != 1 || chatBody.Messages[0].Content != "hi" {
			t.Fatalf("wrong remaining history: %+v", chatBody.Messages)
		}
	})

	t.Run("after", func(t *testing.T) {
		withTimestampTestState(t, TimestampAfter)
		chatBody.Messages = []models.RoleMsg{
			{Role: "user", Content: "hi"},
			{Role: "tool", Content: "[2026-11-09 14:33]", IsTimeStamp: true},
			{Role: "assistant", Content: "hello"},
			{Role: "tool", Content: "[2026-11-09 14:34]", IsTimeStamp: true},
		}
		if !popConversationUnit() {
			t.Fatal("pop failed")
		}
		if len(chatBody.Messages) != 2 {
			t.Fatalf("wrong remaining history: %+v", chatBody.Messages)
		}
		if chatBody.Messages[0].Content != "hi" || !chatBody.Messages[1].IsTimeStamp {
			t.Fatalf("user's own after-stamp should remain: %+v", chatBody.Messages)
		}
	})
}
