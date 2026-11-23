package main

import (
	"context"
	"gf-lt/config"
	"gf-lt/models"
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
	// Must be a real think block (models.ThinkRE), not pseudo think//think markers:
	// form is collapsed/stripped/TTS-skipped by the rest of the app.
	if !models.ThinkRE.MatchString(think.Inject.Content) {
		t.Fatalf("think style has no think block: %q", think.Inject.Content)
	}
	if strings.Contains(think.Inject.Content, "\n/think\n") {
		t.Fatalf("think style still uses pseudo markers: %q", think.Inject.Content)
	}
	if !strings.Contains(think.Inject.Content, "hmm") {
		t.Fatalf("nudge text lost: %q", think.Inject.Content)
	}
	// The cue is what stops prefill from ending the turn immediately after the
	// thought (llama-server prefills a trailing assistant message by default).
	if !strings.Contains(think.Inject.Content, config.DefaultContinueCue) {
		t.Fatalf("continue cue missing: %q", think.Inject.Content)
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

// A nudge whose round came back empty must not linger: the next nudge replaces
// the dangling thought instead of stacking a second one on top of it.
func TestDropStaleNudgeReplacesUnansweredNudge(t *testing.T) {
	setTestCfg(t)
	saved := chatBody
	t.Cleanup(func() { chatBody = saved; clearStaleNudge() })

	chatBody = &models.ChatBody{Messages: []models.RoleMsg{
		{Role: cfg.AssistantRole, Content: "earlier reply"},
	}}
	req := nudgeRequest("hmm", "think")
	// A failed round: the thought was injected and nothing streamed back.
	chatBody.Messages = append(chatBody.Messages, *req.Inject)
	trackNudgeOutcome(req.Inject, "")

	dropStaleNudge()
	if len(chatBody.Messages) != 1 {
		t.Fatalf("stale nudge not removed: %+v", chatBody.Messages)
	}
	if got := strings.TrimSpace(chatBody.Messages[0].Content); got != "earlier reply" {
		t.Fatalf("unexpected content after drop: %q", got)
	}
	if loadStaleNudge() != "" {
		t.Fatal("stale state not cleared after dropping")
	}
}

// Once she answered, the nudge is part of a real message and must stay.
func TestDropStaleNudgeKeepsAnsweredNudge(t *testing.T) {
	setTestCfg(t)
	saved := chatBody
	t.Cleanup(func() { chatBody = saved; clearStaleNudge() })

	req := nudgeRequest("hmm", "think")
	answered := req.Inject.Content + "hey! how are you?"
	chatBody = &models.ChatBody{Messages: []models.RoleMsg{
		{Role: cfg.AssistantRole, Content: answered},
	}}
	setStaleNudge(req.Inject.Content)

	dropStaleNudge()
	if got := chatBody.Messages[0].Content; got != answered {
		t.Fatalf("answered nudge was trimmed: %q", got)
	}
}

func TestTrackNudgeOutcome(t *testing.T) {
	setTestCfg(t)
	t.Cleanup(clearStaleNudge)

	req := nudgeRequest("hmm", "think")

	// whitespace-only stream: the nudge stays pending
	trackNudgeOutcome(req.Inject, " \n\n")
	if loadStaleNudge() != req.Inject.Content {
		t.Fatalf("whitespace-only round should keep the nudge pending: %q", loadStaleNudge())
	}

	// a real reply clears it
	trackNudgeOutcome(req.Inject, "hey! how are you?")
	if loadStaleNudge() != "" {
		t.Fatalf("visible reply should clear the pending nudge: %q", loadStaleNudge())
	}

	// thinking-only output on an ordinary round is not an answer either
	setStaleNudge("previous")
	trackNudgeOutcome(nil, req.Inject.Content)
	if loadStaleNudge() != "previous" {
		t.Fatalf("thinking-only round must not clear the pending nudge: %q", loadStaleNudge())
	}
}

// ContinueCue is localizable: characters that do not speak English can replace
// it, and "" disables it (the injected block stays well formed either way).
func TestNudgeContinueCueOverride(t *testing.T) {
	setTestCfg(t)
	off := ""
	cfg.Proactive.ContinueCue = &off

	got := nudgeRequest("hmm", "think").Inject.Content
	if !models.ThinkRE.MatchString(got) {
		t.Fatalf("block broken by disabled cue: %q", got)
	}
	if strings.Contains(got, config.DefaultContinueCue) {
		t.Fatalf("cue not disabled: %q", got)
	}

	custom := "\nНу всё, напишу ей."
	cfg.Proactive.ContinueCue = &custom
	if got := nudgeRequest("hmm", "think").Inject.Content; !strings.Contains(got, custom) {
		t.Fatalf("custom cue not used: %q", got)
	}
}

// The nudge is gated on the conversation being quiet (either side), not on the
// bot being quiet: a 90s lull in an active session must not trigger one.
func TestNudgeIdleRemaining(t *testing.T) {
	now := time.Now()
	idle := 20 * time.Minute

	if got := nudgeIdleRemaining(0, idle, now); got != 0 {
		t.Fatalf("no round yet: want 0, got %v", got)
	}
	if got := nudgeIdleRemaining(now.Add(-30*time.Minute).UnixNano(), idle, now); got != 0 {
		t.Fatalf("quiet long enough: want 0, got %v", got)
	}
	got := nudgeIdleRemaining(now.Add(-5*time.Minute).UnixNano(), idle, now)
	if got < 14*time.Minute || got > 15*time.Minute+time.Second {
		t.Fatalf("remaining quiet time = %v, want ~15m", got)
	}
	if got := nudgeIdleRemaining(now.Add(-time.Hour).UnixNano(), 0, now); got != 0 {
		t.Fatalf("gate disabled: want 0, got %v", got)
	}
}

// A nudge queued behind a user round must not fire once the user speaks again.
func TestProactiveIdleReached(t *testing.T) {
	savedIdle := proactiveIdleNanos.Load()
	savedLast := lastRoundEnd.Load()
	t.Cleanup(func() {
		proactiveIdleNanos.Store(savedIdle)
		lastRoundEnd.Store(savedLast)
	})

	proactiveIdleNanos.Store(0)
	if !proactiveIdleReached() {
		t.Fatal("no running ticker must never drop a round")
	}

	proactiveIdleNanos.Store(int64(10 * time.Minute))
	lastRoundEnd.Store(time.Now().Add(-time.Minute).UnixNano())
	if proactiveIdleReached() {
		t.Fatal("active conversation must drop the nudge")
	}

	lastRoundEnd.Store(time.Now().Add(-time.Hour).UnixNano())
	if !proactiveIdleReached() {
		t.Fatal("quiet conversation must allow the nudge")
	}
}

func TestNudgeRequestMarkedProactive(t *testing.T) {
	setTestCfg(t)
	for _, style := range []string{"think", "tool", "user"} {
		if req := nudgeRequest("hmm", style); !req.Proactive {
			t.Fatalf("style %q is not marked proactive, chatRound cannot drop it", style)
		}
	}
}

// TestResolveProactiveSettings covers the validation the props table relies on:
// empty/garbage values fall back to the defaults instead of breaking the ticker.
func TestResolveProactiveSettings(t *testing.T) {
	setTestCfg(t)

	s := resolveProactiveSettings(&config.ProactiveConfig{})
	if s.Enabled || s.Style != "think" {
		t.Fatalf("defaults wrong: %+v", s)
	}
	if s.Interval != defaultNudgeInterval || s.FirstAfter != defaultFirstAfter || s.MinIdle != defaultMinIdle {
		t.Fatalf("default durations wrong: %+v", s)
	}
	if len(s.Prompts) == 0 {
		t.Fatal("default prompts should be used")
	}

	s = resolveProactiveSettings(&config.ProactiveConfig{
		Enabled:    true,
		Interval:   "3m",
		FirstAfter: "10s",
		MinIdle:    "nonsense",
		Style:      " TOOL ",
		MaxPerDay:  2,
		Messages:   []string{"custom {{user}}"},
	})
	if !s.Enabled || s.Interval != 3*time.Minute || s.FirstAfter != 10*time.Second {
		t.Fatalf("values not parsed: %+v", s)
	}
	if s.MinIdle != defaultMinIdle {
		t.Fatalf("invalid MinIdle should fall back, got %v", s.MinIdle)
	}
	if s.Style != "tool" {
		t.Fatalf("style not normalized: %q", s.Style)
	}
	if s.MaxPerDay != 2 || len(s.Prompts) != 1 || s.Prompts[0] != "custom {{user}}" {
		t.Fatalf("cap/prompts wrong: %+v", s)
	}

	// An unknown style is coerced instead of silently disabling nudges.
	if got := resolveProactiveSettings(&config.ProactiveConfig{Style: "wat"}).Style; got != "think" {
		t.Fatalf("unknown style should fall back to think, got %q", got)
	}
}

// TestProactiveTickerRuntimeSettings covers the self-contained behaviour: gf-lt
// owns proactive, so the props table can switch it on and off while it runs.
func TestProactiveTickerRuntimeSettings(t *testing.T) {
	setTestCfg(t)
	savedCurrent := proactiveCurrent.Load()
	savedIdle := proactiveIdleNanos.Load()
	savedChan, savedActive := chatRoundChan, activeChatName
	t.Cleanup(func() {
		proactiveCurrent.Store(savedCurrent)
		proactiveIdleNanos.Store(savedIdle)
		chatRoundChan, activeChatName = savedChan, savedActive
	})

	chatRoundChan = make(chan *models.ChatRoundReq, 8)
	activeChatName = "test_chat"
	cfg.Proactive = config.ProactiveConfig{Enabled: false}
	proactiveCurrent.Store(nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go startProactiveTicker(ctx)

	// Disabled: parked, no nudges, no attempt to arm a timer.
	select {
	case req := <-chatRoundChan:
		t.Fatalf("nudged while disabled: %+v", req)
	case <-time.After(150 * time.Millisecond):
	}

	// Enabled at runtime: the first nudge follows FirstAfter.
	cfg.Proactive = config.ProactiveConfig{
		Enabled:    true,
		FirstAfter: "20ms",
		Interval:   "20ms",
		MinIdle:    "0s",
		Style:      "user",
	}
	applyProactiveSettings()
	select {
	case req := <-chatRoundChan:
		if !req.Proactive {
			t.Fatalf("nudge is not marked proactive: %+v", req)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no nudge after enabling proactive at runtime")
	}

	// Disabled again: nudging stops.
	cfg.Proactive.Enabled = false
	applyProactiveSettings()
	for len(chatRoundChan) > 0 {
		<-chatRoundChan
	}
	select {
	case req := <-chatRoundChan:
		t.Fatalf("nudged after disabling: %+v", req)
	case <-time.After(250 * time.Millisecond):
	}
}
