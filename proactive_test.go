package main

import (
	"gf-lt/config"
	"strings"
	"testing"
	"time"
)

func setTestCfg(t *testing.T) {
	t.Helper()
	saved := *cfg
	cfg = &config.Config{
		UserRole:      "user",
		ToolRole:      "tool",
		AssistantRole: "Gemma-chan",
	}
	t.Cleanup(func() { *cfg = saved })
}

func TestJitterDuration(t *testing.T) {
	base := 10 * time.Minute
	for i := 0; i < 200; i++ {
		d := jitterDuration(base)
		if d < base*3/4 || d >= base*5/4 {
			t.Fatalf("jitter out of [0.75,1.25) range: %v", d)
		}
	}
	if got := jitterDuration(0); got != 0 {
		t.Fatalf("zero base should stay zero, got %v", got)
	}
}

func TestRenderNudgePrompt(t *testing.T) {
	setTestCfg(t)
	out := renderNudgePrompt("I wonder what {{user}} is doing? this is {{char}} thinking.")
	if out != "I wonder what user is doing? this is Gemma-chan thinking." {
		t.Fatalf("unexpected render: %q", out)
	}
}

func TestNudgeRequestStyles(t *testing.T) {
	setTestCfg(t)

	think := nudgeRequest("hmm", "think")
	if !think.Resume || think.Inject == nil || think.Inject.Role != cfg.AssistantRole {
		t.Fatalf("think style wrong: %+v", think)
	}
	if !strings.Contains(think.Inject.Content, "think\nhmm\n/think") {
		t.Fatalf("think block malformed: %q", think.Inject.Content)
	}

	tool := nudgeRequest("hmm", "tool")
	if tool.Resume || tool.Inject == nil || tool.Inject.Role != cfg.ToolRole {
		t.Fatalf("tool style wrong: %+v", tool)
	}

	user := nudgeRequest("hmm", "user")
	if user.Inject != nil || user.UserMsg != "hmm" || user.Role != cfg.UserRole {
		t.Fatalf("user style wrong: %+v", user)
	}
}

func TestParseProactiveDuration(t *testing.T) {
	if got := parseProactiveDuration("", time.Minute); got != time.Minute {
		t.Fatalf("empty should fall back, got %v", got)
	}
	if got := parseProactiveDuration("8m", time.Minute); got != 8*time.Minute {
		t.Fatalf("8m should parse, got %v", got)
	}
	if got := parseProactiveDuration("banana", time.Minute); got != time.Minute {
		t.Fatalf("garbage should fall back, got %v", got)
	}
}
