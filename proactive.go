package main

import (
	"context"
	"math/rand"
	"strings"
	"time"

	"gf-lt/models"
	"gf-lt/tools"
)

// Proactive mode: while the bot sits idle, startProactiveTicker nudges her so
// she initiates the conversation herself ("I wonder what the user is doing?"),
// instead of only replying when spoken to.
//
// The nudge is delivered through the normal chatRoundChan pipeline, so the
// reply streams into the TUI, speaks through TTS, and persists to storage
// exactly like any other bot message. The only special part is the
// ChatRoundReq.Inject field: it lets the ticker hand a message to chatRound
// (the single goroutine that owns chatBody) without a data race.
//
// Injection styles (cfg.Proactive.Style):
//   - "think": an assistant think block is appended and the round runs with
//     Resume=true, so the model continues HER OWN thought into a message.
//     History stays clean (one assistant turn), and resume rounds expose no
//     tools, so she cannot derail into tool use — she just talks.
//   - "tool": a tool-role message is appended; she answers it. (Orphan tool
//     results are sanitized to a user message for the API by
//     sanitizeToolMessagesForAPI.)
//   - "user": the nudge arrives as a plain user message; simplest, but it
//     shows up in history as something the user said.

const (
	defaultNudgeInterval = 8 * time.Minute
	defaultFirstAfter    = 90 * time.Second
	defaultMinIdle       = 90 * time.Second
)

// defaultNudgePrompts are the internal thoughts used when cfg.Proactive.Messages
// is empty. They are written as the character's own voice; {{user}} and
// {{char}} are substituted before use (same convention as the syscards).
var defaultNudgePrompts = []string{
	"hmm... it's been a little while since I last talked to {{user}}. I wonder what he is up to right now? maybe I should say hi.",
	"my thoughts keep drifting to {{user}}. I should write him a message! what would I even ask him?",
	"it's quiet... {{user}} hasn't said anything for a bit. I'm a little bored. I'll start the conversation myself this time.",
	"I was just thinking about {{user}}. There is something I have wanted to ask him for a while. let's just say it.",
	"it's been a while since our last chat. is {{user}} busy...? or did he just forget about me? hehe. I should send him a message!",
	"something random just popped into my head that {{user}} would probably find amusing. I should tell him before I forget it!",
}

func startProactiveTicker(ctx context.Context) {
	p := cfg.Proactive
	if !p.Enabled {
		logger.Debug("proactive mode disabled")
		return
	}
	interval := parseProactiveDuration(p.Interval, defaultNudgeInterval)
	firstAfter := parseProactiveDuration(p.FirstAfter, defaultFirstAfter)
	minIdle := parseProactiveDuration(p.MinIdle, defaultMinIdle)
	style := strings.ToLower(strings.TrimSpace(p.Style))
	switch style {
	case "", "think":
		style = "think"
	case "tool", "user":
	default:
		logger.Warn("unknown Proactive.Style, falling back to 'think'", "style", p.Style)
		style = "think"
	}
	prompts := p.Messages
	if len(prompts) == 0 {
		prompts = defaultNudgePrompts
	}
	logger.Info("proactive mode started",
		"style", style, "interval", interval, "first_after", firstAfter,
		"min_idle", minIdle, "max_per_day", p.MaxPerDay)

	wait := firstAfter
	promptIdx := 0
	dayStamp := ""
	sentToday := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = jitterDuration(interval)

		// --- gates: only nudge when it is actually a good moment -----------
		if activeChatName == "" {
			continue // no chat loaded yet
		}
		if cfg.MissionMode || tools.GetCurrentMission() != nil {
			continue // mission mode owns the conversation
		}
		if liveMode.Load() {
			continue // live STT loop is driving turns
		}
		if botRespMode.Load() || toolRunningMode.Load() {
			continue // a round is in flight
		}
		if last := lastRoundEnd.Load(); last != 0 &&
			time.Since(time.Unix(0, last)) < minIdle {
			continue // too soon after the last round
		}
		if p.MaxPerDay > 0 {
			stamp := time.Now().Format("2006-01-02")
			if stamp != dayStamp {
				dayStamp = stamp
				sentToday = 0
			}
			if sentToday >= p.MaxPerDay {
				logger.Debug("proactive daily cap reached, skipping")
				continue
			}
		}

		text := renderNudgePrompt(prompts[promptIdx%len(prompts)])
		promptIdx++
		req := nudgeRequest(text, style)
		select {
		case chatRoundChan <- req:
		case <-ctx.Done():
			return
		}
		if p.MaxPerDay > 0 {
			sentToday++
		}
		logger.Info("proactive nudge sent", "style", style, "text", text)
	}
}

// nudgeRequest builds the round that turns a nudge into a bot-initiated message.
func nudgeRequest(text, style string) *models.ChatRoundReq {
	switch style {
	case "user":
		return &models.ChatRoundReq{Role: cfg.UserRole, UserMsg: text}
	case "tool":
		return &models.ChatRoundReq{
			Role:   cfg.AssistantRole,
			Inject: &models.RoleMsg{Role: cfg.ToolRole, Content: text},
		}
	default: // "think"
		think := "think\n" + text + "\n/think\n"
		return &models.ChatRoundReq{
			Role:   cfg.AssistantRole,
			Resume: true,
			Inject: &models.RoleMsg{Role: cfg.AssistantRole, Content: think},
		}
	}
}

// renderNudgePrompt applies the syscard template convention ({{user}}/{{char}}).
func renderNudgePrompt(tmpl string) string {
	t := strings.ReplaceAll(tmpl, "{{user}}", cfg.UserRole)
	return strings.ReplaceAll(t, "{{char}}", cfg.AssistantRole)
}

// jitterDuration spreads a base interval over [0.75, 1.25) of itself so the
// nudges do not land on a metronome.
func jitterDuration(base time.Duration) time.Duration {
	if base <= 0 {
		return base
	}
	return time.Duration(float64(base) * (0.75 + 0.5*rand.Float64()))
}

func parseProactiveDuration(s string, fallback time.Duration) time.Duration {
	if s == "" {
		return fallback
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		logger.Warn("invalid proactive duration, using fallback", "value", s, "fallback", fallback)
		return fallback
	}
	return d
}
