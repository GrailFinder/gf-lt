package models

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDeepSeekReasoningPlan(t *testing.T) {
	cases := []struct {
		model     string
		effort    string
		wantThink string
		wantLevel string
	}{
		{"deepseek-v4.1-flash", "medium", "enabled", "high"},
		{"deepseek-v4.1-flash", "low", "enabled", "low"},
		{"deepseek-v4.1-flash", "max", "enabled", "max"},
		{"deepseek-v4.1-flash", "none", "", ""},
		{"deepseek-v4-pro", "low", "enabled", "high"},
		{"deepseek-v4-pro", "max", "enabled", "max"},
		{"deepseek-v4-pro", "", "disabled", ""},
		{"deepseek-flash", "medium", "enabled", "high"},
	}
	for _, tc := range cases {
		gotThink, gotLevel := DeepSeekReasoningPlan(tc.model, tc.effort)
		gotType := ""
		if gotThink != nil {
			gotType = gotThink.Type
		}
		if gotType != tc.wantThink || gotLevel != tc.wantLevel {
			t.Errorf("DeepSeekReasoningPlan(%q, %q) = (%q, %q), want (%q, %q)",
				tc.model, tc.effort, gotType, gotLevel, tc.wantThink, tc.wantLevel)
		}
	}
}

func TestPrepareDeepSeekMessages(t *testing.T) {
	msgs := []RoleMsg{
		{Role: "system", Content: "sys", Stats: &ResponseStats{Tokens: 1}},
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello", Stats: &ResponseStats{Tokens: 2}},
	}
	PrepareDeepSeekMessages(msgs, false)

	if msgs[0].Stats != nil || msgs[2].Stats != nil {
		t.Fatal("stats were not stripped from API copy")
	}
	b, err := json.Marshal(msgs[2])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	rc, ok := m["reasoning_content"]
	if !ok {
		t.Fatalf("assistant JSON missing reasoning_content: %s", b)
	}
	if rc != "" {
		t.Errorf("reasoning_content = %v, want empty string", rc)
	}
	if _, ok := m["stats"]; ok {
		t.Errorf("assistant JSON still contains stats: %s", b)
	}

	// Preserve thinking: <think> text moves into reasoning_content and out of content.
	msgs = []RoleMsg{
		{Role: "assistant", Content: "<think>step 1\nstep 2</think>\nfinal"},
	}
	PrepareDeepSeekMessages(msgs, true)
	if msgs[0].ReasoningContent != "step 1\nstep 2" {
		t.Errorf("reasoning_content = %q", msgs[0].ReasoningContent)
	}
	if msgs[0].Content != "final" {
		t.Errorf("content = %q, want final", msgs[0].Content)
	}
	b, _ = json.Marshal(msgs[0])
	if !strings.Contains(string(b), `"reasoning_content":"step 1\nstep 2"`) {
		t.Errorf("marshaled message = %s", b)
	}
}

func TestRoleMsgReasoningContentOnlyWhenEnabled(t *testing.T) {
	m := RoleMsg{Role: "assistant", Content: "hi"}
	b, _ := json.Marshal(m)
	if strings.Contains(string(b), "reasoning_content") {
		t.Errorf("default message unexpectedly has reasoning_content: %s", b)
	}
	m.IncludeReasoningContent = true
	m.ReasoningContent = ""
	b, _ = json.Marshal(m)
	if !strings.Contains(string(b), `"reasoning_content":""`) {
		t.Errorf("flagged empty reasoning_content missing: %s", b)
	}
}
