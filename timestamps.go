package main

import (
	"time"

	"gf-lt/config"
	"gf-lt/models"
)

// Timestamp modes for the TimestampMode config option / props table.
const (
	TimestampOff    = "off"
	TimestampBefore = "before"
	TimestampAfter  = "after"
)

// timestampMode returns the normalized configured mode.
func timestampMode() string {
	if cfg == nil {
		return TimestampOff
	}
	switch cfg.TimestampMode {
	case TimestampBefore, TimestampAfter:
		return cfg.TimestampMode
	default:
		return TimestampOff
	}
}

// timestampLayout returns the Go time layout used to render markers.
func timestampLayout() string {
	if cfg != nil && cfg.TimestampFormat != "" {
		return cfg.TimestampFormat
	}
	return config.DefaultTimestampFormat
}

// newTimestampMessage creates a standalone tool-role date/time marker.
func newTimestampMessage(now time.Time) models.RoleMsg {
	return models.RoleMsg{
		Role:        cfg.ToolRole,
		Content:     now.Format(timestampLayout()),
		IsTimeStamp: true,
	}
}

// isConversationalRole reports whether a message role should receive automatic
// timestamp markers. Tool/system notices are excluded; user, character and
// assistant turns are included.
func isConversationalRole(role string) bool {
	if role == "" || role == "system" || role == "tool" {
		return false
	}
	if cfg != nil && role == cfg.ToolRole {
		return false
	}
	return true
}

// appendChatMessage appends msg to chatBody and inserts a date/time marker
// before or after it according to TimestampMode.
//
// stampAfter must be false for assistant messages: an assistant turn may still
// emit tool calls, and a marker between the tool call and its result would
// break OpenAI-style tool pairing. The caller appends that marker with
// appendAssistantTimestamp once the turn is known to be complete.
func appendChatMessage(msg models.RoleMsg, stampAfter bool) {
	mode := timestampMode()
	stamp := isConversationalRole(msg.Role)
	if stamp && mode == TimestampBefore {
		chatBody.Messages = append(chatBody.Messages, newTimestampMessage(time.Now()))
	}
	chatBody.Messages = append(chatBody.Messages, msg)
	if stamp && stampAfter && mode == TimestampAfter {
		chatBody.Messages = append(chatBody.Messages, newTimestampMessage(time.Now()))
	}
}

// appendAssistantTimestamp appends the "after" marker for a completed
// assistant turn. Call this only when no tool call will follow the message.
func appendAssistantTimestamp() {
	if timestampMode() != TimestampAfter {
		return
	}
	if chatBody == nil || len(chatBody.Messages) == 0 {
		return
	}
	// Do not stack a second marker on an empty/failed turn.
	if isTimeStampMessage(&chatBody.Messages[len(chatBody.Messages)-1]) {
		return
	}
	chatBody.Messages = append(chatBody.Messages, newTimestampMessage(time.Now()))
}

// isTimeStampMessage reports whether a message is any kind of date/time marker,
// including legacy proactive nudge markers (which predate IsTimeStamp).
func isTimeStampMessage(m *models.RoleMsg) bool {
	if m == nil {
		return false
	}
	return m.IsTimeStamp || isNudgeTimeMarker(m.GetText())
}

// isNudgeStamp reports whether a message is a legacy nudge marker rather than a
// general per-message timestamp. Nudge cleanup must not touch general markers.
func isNudgeStamp(m *models.RoleMsg) bool {
	return m != nil && !m.IsTimeStamp && isNudgeTimeMarker(m.GetText())
}

// nextConversationalIndex is the index the next user/character message will
// occupy. In "before" mode a marker is inserted at the current tail first, so
// the message lands one slot later; the TUI prints these indices while typing.
func nextConversationalIndex() int {
	idx := 0
	if chatBody != nil {
		idx = len(chatBody.Messages)
	}
	if timestampMode() == TimestampBefore {
		idx++
	}
	return idx
}

// lastNonStampIndex returns the index of the last message in msgs that is not
// an automatic timestamp marker, or -1 when the slice holds only markers.
// Several commands mean "the last message" and must not pick up a marker.
func lastNonStampIndex(msgs []models.RoleMsg) int {
	idx := len(msgs) - 1
	for idx >= 0 && isTimeStampMessage(&msgs[idx]) {
		idx--
	}
	return idx
}

// popConversationUnit removes the last conversational message together with
// its timestamp markers (before/after). Used by regen, delete-last and /undo so
// markers never linger after the message they describe is gone.
func popConversationUnit() bool {
	if chatBody == nil || len(chatBody.Messages) == 0 {
		return false
	}
	mode := timestampMode()
	msgs := chatBody.Messages

	// Find the last non-marker message: that is the one the user wants gone.
	idx := len(msgs) - 1
	for idx >= 0 && isTimeStampMessage(&msgs[idx]) {
		idx--
	}
	if idx < 0 {
		// Only markers left (e.g. after deleting the last message twice).
		chatBody.Messages = nil
		return true
	}

	start, end := idx, idx+1
	// Markers after it belong to it in "after" mode. They are also dangling
	// if they sit at the tail, so drop them unconditionally.
	for end < len(msgs) && isTimeStampMessage(&msgs[end]) {
		end++
	}
	// A marker directly before it belongs to it in "before" mode. In "after"
	// mode that marker belongs to the previous, still-present message, so keep
	// it. With the feature off we cannot tell, so drop it rather than orphan it.
	if mode != TimestampAfter {
		for start > 0 && isTimeStampMessage(&msgs[start-1]) {
			start--
		}
	}

	chatBody.Messages = append(msgs[:start], msgs[end:]...)
	return true
}

// timestampModeLabel returns the props-table label for a mode.
func timestampModeLabel(mode string) string {
	switch mode {
	case TimestampBefore:
		return "Before"
	case TimestampAfter:
		return "After"
	default:
		return "Off"
	}
}

// timestampModeFromLabel maps a props-table choice back to a mode value.
func timestampModeFromLabel(label string) string {
	switch label {
	case "Before":
		return TimestampBefore
	case "After":
		return TimestampAfter
	default:
		return TimestampOff
	}
}
