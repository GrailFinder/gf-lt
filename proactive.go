package main

import (
	"context"
	"math/rand"
	"strings"
	"sync/atomic"
	"time"

	"gf-lt/config"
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
//   - "think": a proper think block is appended as the last assistant message
//     and the round runs with Resume=true. llama-server prefills a trailing
//     assistant message by default (--prefill-assistant), so the model
//     continues right after the block and writes the message; a server that
//     treats it as a completed turn (or runs --no-prefill-assistant) answers
//     it with a fresh turn instead. History stays clean (one assistant turn
//     once consecutive assistant messages are consolidated), and resume rounds
//     expose no tools, so she cannot derail into tool use — she just talks.
//   - "tool": a tool-role message is appended; she answers it. (Orphan tool
//     results are sanitized to a user message for the API by
//     sanitizeToolMessagesForAPI.)
//   - "user": the nudge arrives as a plain user message; simplest, but it
//     shows up in history as something the user said.
//
// Proactive is self-contained: the ticker lives in this process, so gf-lt just
// has to run. [Proactive] can be edited while it runs (props table,
// applyProactiveSettings) — the ticker reads a resolved snapshot each iteration
// and re-arms on a wake-up, so enabling/disabling/new timings need no restart.

const (
	defaultNudgeInterval = 10 * time.Minute
	defaultFirstAfter    = 90 * time.Second
	// defaultMinIdle is how long the conversation (either side) must have been
	// quiet before she starts one. This is not a "she is quiet" timer: a short
	// value lets a nudge land in the middle of an active session, whenever the
	// user pauses to read or think.
	defaultMinIdle = 10 * time.Minute
	// nudgeGatePoll is how soon a nudge whose conditions are not met yet
	// re-checks (a round in flight, live STT, mission mode), instead of losing a
	// whole interval.
	nudgeGatePoll = 15 * time.Second
)

// defaultNudgePrompts are the internal thoughts used when cfg.Proactive.Messages
// is empty. They are written as the character's own voice; {{user}} and
// {{char}} are substituted before use (same convention as the syscards).
var defaultNudgePrompts = []string{
	"hmm... it's been a little while since I last talked to {{user}}. I wonder what he is up to right now? maybe I should say hi.",
	"my thoughts keep drifting to {{user}}. I should write him a message! maybe I'll just ask how his day has been.",
	"it's quiet... {{user}} hasn't said anything for a bit. I'm a little bored. I'll start the conversation myself this time.",
	"I was just thinking about {{user}}. There is something I have wanted to ask him for a while. let's just say it.",
	"it's been a while since our last chat. is {{user}} busy...? or did he just forget about me? hehe. I should send him a message!",
	"something random just popped into my head that {{user}} would probably find amusing. I should tell him before I forget it!",
}

// proactiveSettings is cfg.Proactive resolved into what the ticker works with.
// The props table can change [Proactive] while gf-lt runs, so the ticker reads
// this snapshot instead of the config struct, which the UI goroutine writes.
type proactiveSettings struct {
	Enabled    bool
	Interval   time.Duration
	FirstAfter time.Duration
	MinIdle    time.Duration
	Style      string
	MaxPerDay  int
	Prompts    []string
}

var (
	proactiveCurrent atomic.Pointer[proactiveSettings]
	// proactiveWake tells the ticker the settings changed. Buffered so a UI
	// callback never blocks on it.
	proactiveWake = make(chan struct{}, 1)
)

// resolveProactiveSettings validates [Proactive], applying the defaults.
func resolveProactiveSettings(p *config.ProactiveConfig) *proactiveSettings {
	s := &proactiveSettings{
		Enabled:    p.Enabled,
		Interval:   parseProactiveDuration(p.Interval, defaultNudgeInterval),
		FirstAfter: parseProactiveDuration(p.FirstAfter, defaultFirstAfter),
		MinIdle:    parseProactiveDuration(p.MinIdle, defaultMinIdle),
		Style:      strings.ToLower(strings.TrimSpace(p.Style)),
		MaxPerDay:  p.MaxPerDay,
		Prompts:    p.Messages,
	}
	switch s.Style {
	case "", "think":
		s.Style = "think"
	case "tool", "user":
	default:
		logger.Warn("unknown Proactive.Style, falling back to 'think'", "style", p.Style)
		s.Style = "think"
	}
	if len(s.Prompts) == 0 {
		s.Prompts = defaultNudgePrompts
	}
	return s
}

// publishProactiveSettings makes s the settings the ticker and chatRound use.
func publishProactiveSettings(s *proactiveSettings) {
	proactiveCurrent.Store(s)
	if s.Enabled {
		// chatRound re-applies this quiet-period gate when it picks a nudge up:
		// the request can wait in chatRoundChan behind a user round, and by then
		// the conversation may be active again.
		proactiveIdleNanos.Store(int64(s.MinIdle))
	} else {
		proactiveIdleNanos.Store(0)
	}
}

// applyProactiveSettings re-reads [Proactive] after a runtime edit (props table)
// and wakes the ticker, so enabling, disabling and new timings take effect at
// once instead of on the next restart.
func applyProactiveSettings() {
	s := resolveProactiveSettings(&cfg.Proactive)
	publishProactiveSettings(s)
	logger.Info("proactive settings applied",
		"enabled", s.Enabled, "style", s.Style, "interval", s.Interval,
		"first_after", s.FirstAfter, "min_idle", s.MinIdle, "max_per_day", s.MaxPerDay)
	select {
	case proactiveWake <- struct{}{}:
	default: // a wake-up is already pending
	}
}

// proactiveStyleLabel is the style actually in use, for the props table
// (empty or unknown config resolves to "think").
func proactiveStyleLabel() string {
	switch style := strings.ToLower(strings.TrimSpace(cfg.Proactive.Style)); style {
	case "tool", "user":
		return style
	default:
		return "think"
	}
}

func startProactiveTicker(ctx context.Context) {
	s := resolveProactiveSettings(&cfg.Proactive)
	publishProactiveSettings(s)
	if s.Enabled {
		logger.Info("proactive mode started",
			"style", s.Style, "interval", s.Interval, "first_after", s.FirstAfter,
			"min_idle", s.MinIdle, "max_per_day", s.MaxPerDay)
	} else {
		logger.Debug("proactive mode disabled")
	}

	promptIdx := 0
	dayStamp := ""
	sentToday := 0
	wait := time.Duration(-1) // negative: decide the wait from the settings
	for {
		s = proactiveCurrent.Load()
		if s == nil || !s.Enabled {
			// Parked until the props table flips [Proactive] on (or gf-lt stops).
			select {
			case <-ctx.Done():
				return
			case <-proactiveWake:
				wait = -1
				continue
			}
		}
		if wait < 0 {
			wait = s.FirstAfter
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-proactiveWake:
			// Settings changed: re-evaluate now, including the first wait.
			timer.Stop()
			wait = -1
			continue
		case <-timer.C:
		}

		// A nudge may only start a conversation that has been quiet for
		// MinIdle. While it is active, sleep exactly until the quiet period
		// ends rather than nudging into the middle of a session (and rather
		// than losing a whole interval to a skip).
		if idleFor := nudgeIdleRemaining(lastRoundEnd.Load(), s.MinIdle, time.Now()); idleFor > 0 {
			wait = idleFor
			continue
		}

		// --- gates: only nudge when it is actually a good moment -----------
		if activeChatName == "" ||
			cfg.MissionMode || tools.GetCurrentMission() != nil ||
			liveMode.Load() ||
			botRespMode.Load() || toolRunningMode.Load() {
			wait = nudgeGatePoll // transient condition: re-check soon
			continue
		}
		if s.MaxPerDay > 0 {
			stamp := time.Now().Format("2006-01-02")
			if stamp != dayStamp {
				dayStamp = stamp
				sentToday = 0
			}
			if sentToday >= s.MaxPerDay {
				logger.Debug("proactive daily cap reached, skipping")
				wait = jitterDuration(s.Interval)
				continue
			}
		}

		text := renderNudgePrompt(s.Prompts[promptIdx%len(s.Prompts)])
		promptIdx++
		req := nudgeRequest(text, s.Style)
		select {
		case chatRoundChan <- req:
		case <-ctx.Done():
			return
		}
		if s.MaxPerDay > 0 {
			sentToday++
		}
		logger.Info("proactive nudge sent", "style", s.Style, "text", text)
		// She just spoke: the conversation has to go quiet again for MinIdle
		// before she may speak again, and consecutive nudges stay Interval apart.
		wait = jitterDuration(longerDuration(s.Interval, s.MinIdle))
	}
}

// nudgeTimeMarkLayout is the stamp inserted between her last message and a
// nudge thought. Deliberately a bare RFC3339-like date+time in brackets: the
// model needs to know *when* it is, nothing else, and the brackets make it
// unambiguous as a marker.
const nudgeTimeMarkLayout = "[2006-01-02 15:04]"

// legacyNudgeTimeMarkPrefix marks the format written by earlier builds
// ("Current date/time: Mon, Jan 2 15:04 (MST)"); still recognised so existing
// chats migrate instead of leaving orphan text in the history.
const legacyNudgeTimeMarkPrefix = "Current date/time: "

// buildNudgeTimeMarker formats the stamp for the current round.
func buildNudgeTimeMarker() string {
	return time.Now().Format(nudgeTimeMarkLayout)
}

// isNudgeTimeMarker reports whether a message is exactly a time stamp: such
// messages only exist to timestamp her previous turn inside the round prompt.
// They are kept in the stored history (so the stamp survives restarts),
// rewritten for the API and excluded from tool-call pattern detection.
func isNudgeTimeMarker(content string) bool {
	_, ok := parseNudgeTimeMarker(content)
	return ok
}

// parseNudgeTimeMarker recovers the moment a stamp denotes, in either the
// current or the legacy layout. The legacy form parsed "01:52 (MSK)" as a zone
// when the layout carried (MST), so its zone suffix is dropped before parsing.
func parseNudgeTimeMarker(content string) (time.Time, bool) {
	content = strings.TrimSpace(content)
	if t, err := time.Parse(nudgeTimeMarkLayout, content); err == nil {
		return t, true
	}
	rest, ok := strings.CutPrefix(content, legacyNudgeTimeMarkPrefix)
	if !ok {
		return time.Time{}, false
	}
	if i := strings.LastIndex(rest, " ("); i > 0 {
		rest = rest[:i]
	}
	if t, err := time.Parse("Mon, Jan 2 15:04", strings.TrimSpace(rest)); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// nudgeRequest builds the round that turns a nudge into a bot-initiated message.
func nudgeRequest(text, style string) *models.ChatRoundReq {
	switch style {
	case "user":
		return &models.ChatRoundReq{Role: cfg.UserRole, UserMsg: text, Proactive: true, TimeMarker: buildNudgeTimeMarker()}
	case "tool":
		return &models.ChatRoundReq{
			Role:       cfg.AssistantRole,
			Inject:     &models.RoleMsg{Role: cfg.ToolRole, Content: text},
			Proactive:  true,
			TimeMarker: buildNudgeTimeMarker(),
		}
	default: // "think"
		// A real think block (models.ThinkRE), not pseudo `think`/`/think`
		// markers: only this form is collapsed by Alt+T, dropped when
		// StoreThinking=false, stripped for the API when StripThinkingFromAPI
		// is set, and never handed to TTS.
		//
		// It is left closed on purpose: llama-server prefills a trailing
		// assistant message by default, so the model continues right after the
		// block and writes the message; an unclosed block would leak the tag
		// into her reply (and break ThinkRE/Alt+T while it streams).
		//
		// The cue matters: a thought that trails off is frequently followed by
		// an immediate EOS (measured ~7/12 nudges silent on a 27B with the
		// production template). A line that resolves to speak drops that to
		// ~0/12. It sits inside the block, so it is never shown or spoken.
		think := "<think>\n" + text + cfg.Proactive.ContinueCueText() + "\n</think>\n"
		return &models.ChatRoundReq{
			Role:       cfg.AssistantRole,
			Resume:     true,
			Inject:     &models.RoleMsg{Role: cfg.AssistantRole, Content: think},
			Proactive:  true,
			TimeMarker: buildNudgeTimeMarker(),
		}
	}
}

// renderNudgePrompt applies the syscard template convention ({{user}}/{{char}}).
func renderNudgePrompt(tmpl string) string {
	t := strings.ReplaceAll(tmpl, "{{user}}", cfg.UserRole)
	return strings.ReplaceAll(t, "{{char}}", cfg.AssistantRole)
}

// staleNudge holds the text of the most recent nudge that has not produced a
// visible reply yet ("" when there is none). A nudge round can come back empty
// (model down, empty answer, thinking only); keeping that thought in history
// would make the next nudge append a second one on top of it, so chatRound drops
// the dangling block before injecting a fresh nudge.
var staleNudge atomic.Value // string

func setStaleNudge(text string) { staleNudge.Store(text) }
func clearStaleNudge()          { staleNudge.Store("") }

func loadStaleNudge() string {
	if v, ok := staleNudge.Load().(string); ok {
		return v
	}
	return ""
}

// trackNudgeOutcome records whether a finished round answered the nudge that
// started it. respText is the text the model produced this round, so a round
// that returned only whitespace (or only a think block) counts as unanswered.
// Runs inside chatRound, after the reply is merged into the message.
func trackNudgeOutcome(injected *models.RoleMsg, respText string) {
	if strings.TrimSpace(models.ThinkRE.ReplaceAllString(respText, "")) != "" {
		clearStaleNudge() // she said something; nothing left to replace
		return
	}
	if injected != nil {
		setStaleNudge(injected.Content)
	}
}

// dropStaleNudge removes an unanswered nudge (and the time stamp that preceded
// it) from the tail of the history so a retry replaces it instead of stacking
// another thought — and another stamp — on top. Must run on the chat goroutine:
// chatRound is the only writer of chatBody.
func dropStaleNudge() {
	stale := strings.TrimRight(loadStaleNudge(), "\n")
	if stale == "" || chatBody == nil || len(chatBody.Messages) == 0 {
		return
	}
	msgs := chatBody.Messages

	// Stamps left behind by earlier failed attempts sit at the tail when their
	// thought was already replaced; they carry no information without it.
	cut := len(msgs)
	for cut > 0 && msgs[cut-1].Role == cfg.ToolRole && isTimeStampMessage(&msgs[cut-1]) {
		cut--
	}
	if cut == 0 {
		return // only stamps: leave them to the load-time cleanup
	}

	content := strings.TrimRight(msgs[cut-1].Content, "\n")
	if !strings.HasSuffix(content, stale) {
		return // answered, or the history moved on: leave it alone
	}

	trimmed := strings.TrimRight(strings.TrimSuffix(content, stale), " \t\r\n")
	if trimmed == "" {
		// the message held nothing but that thought: drop it with its stamp
		cut--
		// In "before" mode the marker directly above the nudge belongs to it.
		// In "after" mode that marker belongs to the previous, still-valid
		// message, so only legacy nudge markers are dropped here.
		if cut > 0 && msgs[cut-1].Role == cfg.ToolRole && isTimeStampMessage(&msgs[cut-1]) &&
			(timestampMode() != TimestampAfter || isNudgeStamp(&msgs[cut-1])) {
			cut--
		}
	} else {
		msgs[cut-1].Content = trimmed + "\n"
	}
	chatBody.Messages = msgs[:cut]
	logger.Debug("dropped unanswered nudge before injecting a new one", "len", len(stale))
	clearStaleNudge()
}

// proactiveIdleNanos is the quiet period the running ticker enforces (0 = the
// ticker is not running). Written once when the ticker starts, read by
// chatRound.
var proactiveIdleNanos atomic.Int64

// nudgeIdleRemaining reports how much quiet time is still missing before a nudge
// may fire; zero means the conversation has been quiet long enough.
func nudgeIdleRemaining(lastRoundEndNanos int64, minIdle time.Duration, now time.Time) time.Duration {
	if minIdle <= 0 || lastRoundEndNanos == 0 {
		return 0 // gate disabled, or nothing has happened yet
	}
	deadline := time.Unix(0, lastRoundEndNanos).Add(minIdle)
	if !now.Before(deadline) {
		return 0
	}
	left := deadline.Sub(now)
	if left < time.Second {
		left = time.Second // do not spin on rounding
	}
	return left
}

// proactiveIdleReached reports whether the conversation has been quiet long
// enough for a nudge. chatRound uses it to drop a nudge that waited in the
// channel while the user started talking again.
func proactiveIdleReached() bool {
	idle := time.Duration(proactiveIdleNanos.Load())
	if idle <= 0 {
		return true // proactive mode is not running: never drop
	}
	return nudgeIdleRemaining(lastRoundEnd.Load(), idle, time.Now()) == 0
}

func longerDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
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
