package main

import (
	"errors"
	"gf-lt/config"
	"gf-lt/models"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestChooseCompactSplit(t *testing.T) {
	origCfg := cfg
	t.Cleanup(func() { cfg = origCfg })
	cfg = &config.Config{UserRole: "user", ToolRole: "tool", AssistantRole: "assistant"}

	t.Run("respects budget and cuts at user boundary", func(t *testing.T) {
		msgs := []models.RoleMsg{
			{Role: "system", Content: "persona"},
			{Role: "user", Content: "u1"},
			{Role: "assistant", Content: "a1"},
			{Role: "user", Content: "u2"},
			{Role: "assistant", Content: "a2"},
			{Role: "user", Content: "u3"},
			{Role: "assistant", Content: "a3"},
		}
		for i := range msgs {
			msgs[i].Stats = &models.ResponseStats{Tokens: 10}
		}
		// Budget 35 keeps a3/u3/a2 (30 tokens); the raw cut lands on a2, so it
		// advances to the next user message (u3) to start the tail at a turn.
		got := chooseCompactSplit(msgs, leadingSystemCount(msgs), 35)
		if got != 5 {
			t.Fatalf("split = %d, want 5 (u3)", got)
		}
	})

	t.Run("does not orphan a tool result from its call", func(t *testing.T) {
		msgs := []models.RoleMsg{
			{Role: "system", Content: "persona"},
			{Role: "user", Content: "run it"},
			{Role: "assistant", ToolCalls: []models.ToolCall{{
				ID: "c1", Type: "function",
				FuncCall: models.ToolCallFunction{Name: "bash", Args: strings.Repeat("x", 200)},
			}}},
			{Role: "tool", Content: strings.Repeat("y", 40), ToolCallID: "c1"},
			{Role: "assistant", Content: "done"},
		}
		// Budget 11 fits the 1-token reply and 10-token tool result, so the raw
		// cut lands on the tool result. The split must back up to include the
		// assistant tool call that produced it.
		got := chooseCompactSplit(msgs, leadingSystemCount(msgs), 11)
		if got != 2 {
			t.Fatalf("split = %d, want 2 (assistant tool call)", got)
		}
	})

	t.Run("nothing to summarize when the budget fits everything", func(t *testing.T) {
		msgs := []models.RoleMsg{
			{Role: "system", Content: "persona"},
			{Role: "user", Content: "u1"},
			{Role: "assistant", Content: "a1"},
		}
		got := chooseCompactSplit(msgs, leadingSystemCount(msgs), 100000)
		if got != 1 {
			t.Fatalf("split = %d, want 1 (system prefix end)", got)
		}
	})
}

func TestBuildCompactedMessages(t *testing.T) {
	msgs := []models.RoleMsg{
		{Role: "system", Content: "persona"},
		{Role: "user", Content: "old"},
		{Role: "assistant", Content: "old answer"},
		{Role: "user", Content: "recent"},
		{Role: "assistant", Content: "recent answer"},
	}
	out := buildCompactedMessages(msgs, 3, "  short summary  ")
	if len(out) != 4 {
		t.Fatalf("len(out) = %d, want 4", len(out))
	}
	if out[0].Role != "system" || out[0].Content != "persona" {
		t.Fatalf("leading system message not preserved: %+v", out[0])
	}
	if out[1].Role != "system" || !strings.Contains(out[1].Content, "short summary") {
		t.Fatalf("summary message missing: %+v", out[1])
	}
	if out[2].Content != "recent" || out[3].Content != "recent answer" {
		t.Fatalf("kept tail wrong: %+v", out[2:])
	}

	// A previous compaction summary must be folded into the next summary, not
	// mistaken for a preserved leading system prompt.
	again := []models.RoleMsg{
		{Role: "system", Content: "persona"},
		{Role: "system", Content: contextSummaryPrefix + "\nolder summary"},
		{Role: "user", Content: "mid"},
		{Role: "assistant", Content: "mid answer"},
		{Role: "user", Content: "new"},
		{Role: "assistant", Content: "new answer"},
	}
	if got := leadingSystemCount(again); got != 1 {
		t.Fatalf("leadingSystemCount = %d, want 1", got)
	}
	out = buildCompactedMessages(again, 4, "new summary")
	if len(out) != 4 || out[0].Content != "persona" || !strings.Contains(out[1].Content, "new summary") {
		t.Fatalf("recompaction output wrong: %+v", out)
	}
	if strings.Contains(out[1].Content, "older summary") {
		// The old summary was in the summarized span, so only the new one remains.
		t.Fatalf("stale summary survived compaction: %+v", out[1])
	}
}

func TestMaybeAutoCompact(t *testing.T) {
	origCfg, origBody, origLogger := cfg, chatBody, logger
	origSummarizer, origFailures, origSlotTokens := compactSummarizer, compactFailures, cachedSlotTokens
	t.Cleanup(func() {
		cfg, chatBody, logger = origCfg, origBody, origLogger
		compactSummarizer, compactFailures, cachedSlotTokens = origSummarizer, origFailures, origSlotTokens
	})

	logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg = &config.Config{
		CurrentAPI:    "https://api.deepseek.com/chat/completions",
		UserRole:      "user",
		ToolRole:      "tool",
		AssistantRole: "assistant",
		CLIMode:       true,
		MissionMode:   true,
	}
	cachedSlotTokens = 0
	compactFailures = 0

	saturate := func() *models.ChatBody {
		return &models.ChatBody{
			Model: "deepseek-chat",
			Messages: []models.RoleMsg{
				{Role: "system", Content: "persona"},
				{Role: "user", Content: "old task", Stats: &models.ResponseStats{Tokens: 120000}},
				{Role: "assistant", Content: "recent answer"},
			},
		}
	}

	t.Run("compacts above the threshold", func(t *testing.T) {
		chatBody = saturate()
		cachedSlotTokens = 0
		compactFailures = 0
		var summarized []models.RoleMsg
		compactSummarizer = func(msgs []models.RoleMsg) (string, error) {
			summarized = append([]models.RoleMsg(nil), msgs...)
			return "SUMMARY", nil
		}
		if !maybeAutoCompact() {
			t.Fatal("maybeAutoCompact() = false, want true")
		}
		if len(summarized) != 1 || summarized[0].Content != "old task" {
			t.Fatalf("summarizer got %+v, want only the old user message", summarized)
		}
		if len(chatBody.Messages) != 3 {
			t.Fatalf("len(messages) = %d, want 3", len(chatBody.Messages))
		}
		if chatBody.Messages[0].Content != "persona" {
			t.Fatalf("leading system prompt lost: %+v", chatBody.Messages[0])
		}
		if chatBody.Messages[1].Role != "system" || !strings.Contains(chatBody.Messages[1].Content, "SUMMARY") {
			t.Fatalf("summary message missing: %+v", chatBody.Messages[1])
		}
		if compactFailures != 0 {
			t.Fatalf("compactFailures = %d, want 0", compactFailures)
		}
	})

	t.Run("does nothing below the threshold", func(t *testing.T) {
		chatBody = saturate()
		chatBody.Messages[1].Stats = &models.ResponseStats{Tokens: 1000}
		before := len(chatBody.Messages)
		called := false
		compactSummarizer = func([]models.RoleMsg) (string, error) {
			called = true
			return "SUMMARY", nil
		}
		if maybeAutoCompact() {
			t.Fatal("maybeAutoCompact() = true below threshold")
		}
		if called {
			t.Fatal("summarizer called below threshold")
		}
		if len(chatBody.Messages) != before {
			t.Fatal("history changed below threshold")
		}
	})

	t.Run("failure keeps history and increments counter", func(t *testing.T) {
		chatBody = saturate()
		compactFailures = 0
		compactSummarizer = func([]models.RoleMsg) (string, error) {
			return "", errors.New("boom")
		}
		if maybeAutoCompact() {
			t.Fatal("maybeAutoCompact() = true on summarizer failure")
		}
		if compactFailures != 1 {
			t.Fatalf("compactFailures = %d, want 1", compactFailures)
		}
		if len(chatBody.Messages) != 3 || chatBody.Messages[1].Content != "old task" {
			t.Fatal("history was modified after a failed summary")
		}
	})

	t.Run("can be disabled", func(t *testing.T) {
		off := false
		cfg.AutoCompact = &off
		chatBody = saturate()
		called := false
		compactSummarizer = func([]models.RoleMsg) (string, error) {
			called = true
			return "SUMMARY", nil
		}
		if maybeAutoCompact() {
			t.Fatal("maybeAutoCompact() = true when disabled")
		}
		if called {
			t.Fatal("summarizer called when disabled")
		}
	})
}
