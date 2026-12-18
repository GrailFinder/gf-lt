package main

import (
	"strings"
	"testing"

	"gf-lt/models"
)

func collapsedToolMessages() []models.RoleMsg {
	return []models.RoleMsg{
		{Role: "user", Content: "start"},
		{Role: "assistant", ToolCalls: []models.ToolCall{
			{ID: "call_1", FuncCall: models.ToolCallFunction{Name: "first_tool", Args: `{"command":"first"}`}},
			{ID: "call_2", FuncCall: models.ToolCallFunction{Name: "bash", Args: `{"command":"grep tiger docs"}`}},
		}},
		{Role: "tool", ToolCallID: "call_2", Content: "1265:Scene: tiger_mall_shiny (docs/tiger.md)"},
		{Role: "assistant", Content: "done"},
	}
}

func TestExpandedToolCallsRenderAsCleanRows(t *testing.T) {
	withTimestampTestState(t, TimestampOff)
	old := toolModeShown.Load()
	toolModeShown.Store(true)
	t.Cleanup(func() { toolModeShown.Store(old) })

	msgs := []models.RoleMsg{
		{Role: "user", Content: "start"},
		{Role: "assistant", ToolCalls: []models.ToolCall{
			{ID: "call_1", FuncCall: models.ToolCallFunction{Name: "bash", Args: `{"command":"grep tiger docs","timeout":120}`}},
			{ID: "call_2", FuncCall: models.ToolCallFunction{Name: "read", Args: `{"path":"docs/tiger.md"}`}},
		}},
		{Role: "tool", ToolCallID: "call_1", Content: "line one\nline two"},
		{Role: "tool", ToolCallID: "call_2", Content: ""},
		{Role: "assistant", Content: "done"},
	}
	got := strings.Join(chatToTextSlice(msgs, false), "\n")
	for _, want := range []string{
		"●", "bash>", "grep tiger docs",
		"line one", "line two",
		"read>", "docs/tiger.md", "(empty)", "done",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("expanded tool block missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "timeout") || strings.Contains(got, `"command"`) {
		t.Fatalf("expanded tool block should use compact args, got:\n%s", got)
	}
	for _, unwanted := range []string{"tool call:", "args:", "id:", "<tool>:"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("expanded tool block still contains messy %q:\n%s", unwanted, got)
		}
	}
	if strings.Index(got, "bash>") > strings.Index(got, "read>") {
		t.Fatalf("tool calls out of order:\n%s", got)
	}
}

func TestCollapsedToolBlockShowsLastCallAndOutputPreview(t *testing.T) {
	withTimestampTestState(t, TimestampOff)
	old := toolModeShown.Load()
	toolModeShown.Store(false)
	t.Cleanup(func() { toolModeShown.Store(old) })

	got := strings.Join(chatToTextSlice(collapsedToolMessages(), false), "\n")
	for _, want := range []string{
		"~~2 tool calls and responses~~",
		"●",
		"bash>",
		"grep tiger docs",
		"│",
		"1265:Scene: tiger_mall_shiny",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("collapsed summary missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"command"`) || strings.Contains(got, "first_tool") {
		t.Fatalf("preview should use the last tool call with compact args, got:\n%s", got)
	}
}

func TestCollapsedToolPreviewTruncatesArgsAndOutput(t *testing.T) {
	withTimestampTestState(t, TimestampOff)
	old := toolModeShown.Load()
	toolModeShown.Store(false)
	t.Cleanup(func() { toolModeShown.Store(old) })

	msgs := []models.RoleMsg{
		{Role: "user", Content: "start"},
		{Role: "assistant", ToolCalls: []models.ToolCall{{
			ID: "call_1",
			FuncCall: models.ToolCallFunction{
				Name: "bash",
				Args: `{"command":"` + strings.Repeat("a", 100) + `ARGS_TAIL"}`,
			},
		}}},
		{Role: "tool", ToolCallID: "call_1", Content: strings.Repeat("b", 200) + "OUTPUT_TAIL"},
	}
	got := strings.Join(chatToTextSlice(msgs, false), "\n")
	if strings.Contains(got, "ARGS_TAIL") {
		t.Fatalf("args preview was not truncated:\n%s", got)
	}
	if strings.Contains(got, "OUTPUT_TAIL") {
		t.Fatalf("output preview was not truncated:\n%s", got)
	}
	if !strings.Contains(got, "…") {
		t.Fatalf("truncated preview should show an ellipsis:\n%s", got)
	}
}

func TestCollapsedToolPreviewHandlesEmptyOutput(t *testing.T) {
	withTimestampTestState(t, TimestampOff)
	old := toolModeShown.Load()
	toolModeShown.Store(false)
	t.Cleanup(func() { toolModeShown.Store(old) })

	msgs := []models.RoleMsg{
		{Role: "user", Content: "start"},
		{Role: "assistant", ToolCalls: []models.ToolCall{{
			ID:       "call_1",
			FuncCall: models.ToolCallFunction{Name: "bash", Args: `{"command":"true"}`},
		}}},
		{Role: "tool", ToolCallID: "call_1", Content: ""},
	}
	got := strings.Join(chatToTextSlice(msgs, false), "\n")
	if !strings.Contains(got, "(empty)") {
		t.Fatalf("empty output should be explicit:\n%s", got)
	}
}
