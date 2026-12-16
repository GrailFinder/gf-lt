package main

import (
	"fmt"
	"gf-lt/models"
	"gf-lt/tools"
	"strings"
)

const (
	defaultCompactThresholdPercent = 90
	defaultCompactKeepDivisor      = 5 // keep roughly the most recent 20% of the window
	minCompactKeepTokens           = 512
	fallbackContextWindow          = 16384
	contextSummaryPrefix           = "[Context summary of previous conversation]"
)

// compactSummarizer is the LLM-backed summarizer used by maybeAutoCompact.
// It is a variable so tests can substitute a stub without touching the network.
var compactSummarizer = tools.SummarizeChat

// compactFailures counts consecutive failed summarization attempts. Mission
// mode uses it to abort when the context stays saturated and compression keeps
// failing; interactive modes just log and continue with the full history.
var compactFailures int

func resetCompactFailures() {
	compactFailures = 0
}

func compactThresholdPercent() int {
	if cfg != nil && cfg.CompactThresholdPercent > 0 {
		p := cfg.CompactThresholdPercent
		if p > 100 {
			p = 100
		}
		return p
	}
	return defaultCompactThresholdPercent
}

// compactThresholdTokens returns the token count at which auto-compaction
// starts for a model with the given context window.
func compactThresholdTokens(maxCtx int) int {
	if maxCtx <= 0 {
		maxCtx = fallbackContextWindow
	}
	return maxCtx * compactThresholdPercent() / 100
}

// compactKeepBudget returns how many tokens of recent history should be kept
// unsummarized. CompactKeepTokens overrides the derived default.
func compactKeepBudget(maxCtx int) int {
	if cfg != nil && cfg.CompactKeepTokens > 0 {
		return cfg.CompactKeepTokens
	}
	if maxCtx <= 0 {
		maxCtx = fallbackContextWindow
	}
	budget := maxCtx / defaultCompactKeepDivisor
	if budget < minCompactKeepTokens {
		budget = minCompactKeepTokens
	}
	if budget > maxCtx {
		budget = maxCtx
	}
	return budget
}

// estimateMessageTokens estimates one message's token cost. Live responses
// carry the completion token count in Stats; everything else is estimated from
// text at roughly 4 characters per token.
func estimateMessageTokens(m *models.RoleMsg) int {
	if m == nil {
		return 0
	}
	if m.Stats != nil && m.Stats.Tokens > 0 {
		return m.Stats.Tokens
	}
	chars := len(m.GetText())
	for i := range m.ToolCalls {
		chars += len(m.ToolCalls[i].FuncCall.Name) + len(m.ToolCalls[i].FuncCall.Args)
	}
	if m.ToolCall != nil {
		chars += len(m.ToolCall.FuncCall.Name) + len(m.ToolCall.FuncCall.Args)
	}
	return chars / 4
}

func estimateMessagesTokens(msgs []models.RoleMsg) int {
	total := 0
	for i := range msgs {
		total += estimateMessageTokens(&msgs[i])
	}
	return total
}

// leadingSystemCount returns the number of consecutive system messages at the
// front of the history. These carry the persona/card or mission prompt and are
// preserved verbatim across compaction; only the conversation after them is
// summarized.
func leadingSystemCount(msgs []models.RoleMsg) int {
	n := 0
	for n < len(msgs) && msgs[n].Role == "system" {
		// A summary from an earlier compaction is not a preserved prompt: it must
		// be folded into the next summary instead of accumulating forever.
		if strings.HasPrefix(msgs[n].Content, contextSummaryPrefix) {
			break
		}
		n++
	}
	return n
}

func isToolResultMessage(m *models.RoleMsg) bool {
	if m == nil || m.IsTimeStamp {
		return false
	}
	if m.Role == "tool" {
		return true
	}
	return cfg != nil && m.Role == cfg.ToolRole
}

func isUserBoundaryMessage(m *models.RoleMsg) bool {
	if m == nil || m.IsTimeStamp {
		return false
	}
	if m.Role == "user" {
		return true
	}
	return cfg != nil && m.Role == cfg.UserRole
}

// chooseCompactSplit picks the index where the unsummarized tail begins.
//
// It walks backwards from the end, keeping messages until the recent-token
// budget is reached, so the tail stays roughly keepBudget tokens no matter how
// many messages that is. It never starts the tail at a tool result (which
// would orphan it from the assistant tool call before it) and prefers a user
// message boundary so complete turns stay intact. start is the end of the
// preserved leading system prefix.
func chooseCompactSplit(msgs []models.RoleMsg, start, keepBudget int) int {
	if start < 0 {
		start = 0
	}
	if start >= len(msgs) {
		return -1
	}
	if keepBudget < 0 {
		keepBudget = 0
	}

	tokens := 0
	cut := len(msgs)
	for i := len(msgs) - 1; i >= start; i-- {
		t := estimateMessageTokens(&msgs[i])
		// Always keep at least the last message, even if it alone exceeds the
		// budget; otherwise nothing could be compacted when one tool result is
		// huge.
		if cut < len(msgs) && tokens+t > keepBudget {
			break
		}
		tokens += t
		cut = i
	}
	if cut >= len(msgs) {
		cut = len(msgs) - 1
	}

	// Do not leave a tool result at the head of the kept tail without the
	// assistant tool call it belongs to.
	for cut > start && isToolResultMessage(&msgs[cut]) {
		cut--
	}

	// Prefer the next user message so the kept tail starts at a complete turn.
	for i := cut; i < len(msgs); i++ {
		if isUserBoundaryMessage(&msgs[i]) {
			cut = i
			break
		}
	}
	return cut
}

// buildCompactedMessages replaces msgs[:split] with a summary message while
// preserving any leading system messages (the persona/card or mission prompt).
func buildCompactedMessages(msgs []models.RoleMsg, split int, summary string) []models.RoleMsg {
	lead := leadingSystemCount(msgs)
	if split < lead {
		split = lead
	}
	if split > len(msgs) {
		split = len(msgs)
	}
	kept := msgs[split:]
	out := make([]models.RoleMsg, 0, lead+1+len(kept))
	out = append(out, msgs[:lead]...)
	out = append(out, models.RoleMsg{
		Role:    "system",
		Content: fmt.Sprintf("%s\n%s", contextSummaryPrefix, strings.TrimSpace(summary)),
	})
	out = append(out, kept...)
	return out
}

// maybeAutoCompact checks whether the context has crossed the compaction
// threshold and, if so, summarizes older messages and replaces them in
// chatBody. It returns true when the history was compacted.
func maybeAutoCompact() bool {
	if cfg == nil || chatBody == nil || !cfg.ShouldAutoCompact() {
		return false
	}
	maxCtx := getMaxContextTokens()
	if maxCtx <= 0 {
		maxCtx = fallbackContextWindow
	}
	contextTokens := getContextTokens()
	if contextTokens <= 0 || contextTokens < compactThresholdTokens(maxCtx) {
		return false
	}

	msgs := chatBody.Messages
	lead := leadingSystemCount(msgs)
	split := chooseCompactSplit(msgs, lead, compactKeepBudget(maxCtx))
	if split <= lead || split >= len(msgs) {
		if logger != nil {
			logger.Debug("context above compact threshold but nothing to summarize",
				"context_tokens", contextTokens, "max_tokens", maxCtx, "messages", len(msgs))
		}
		return false
	}

	toSummarize := msgs[lead:split]
	summary, err := compactSummarizer(toSummarize)
	if err != nil || strings.TrimSpace(summary) == "" {
		compactFailures++
		if logger != nil {
			logger.Warn("context compaction failed, keeping history",
				"error", err, "consecutive_failures", compactFailures,
				"context_tokens", contextTokens, "max_tokens", maxCtx)
		}
		return false
	}

	compactFailures = 0
	chatBody.Messages = buildCompactedMessages(msgs, split, summary)
	cachedSlotTokens = 0 // stale after rewriting the history

	summarizedCount := split - lead
	keptCount := len(msgs) - split
	if logger != nil {
		logger.Info("context compacted",
			"summarized_messages", summarizedCount,
			"kept_messages", keptCount,
			"summary_len", len(summary),
			"context_tokens_before", contextTokens,
			"max_tokens", maxCtx)
	}

	if !cfg.MissionMode {
		if _, ok := chatMap[activeChatName]; ok {
			if err := updateStorageChat(activeChatName, chatBody.Messages); err != nil && logger != nil {
				logger.Warn("failed to update storage after compaction", "error", err, "name", activeChatName)
			}
		}
		if !cfg.CLIMode {
			// Do not rebuild the transcript here: the user's new message may
			// already be printed but not yet appended by FormMsg. The end-of-round
			// refresh will render the compacted history.
			updateStatusLine()
		}
	}
	showToast("info", fmt.Sprintf("Context compacted: %d messages summarized, %d kept", summarizedCount, keptCount))
	return true
}
