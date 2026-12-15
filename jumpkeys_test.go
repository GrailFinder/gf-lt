package main

import (
	"strings"
	"testing"

	"gf-lt/config"
	"gf-lt/models"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// testViewHeight is the viewport the transcript is laid out in below. It is
// tall enough to show more than one message, which is what the jump needs to be
// meaningful.
const testViewHeight = 10

// setupChatView installs a textView showing msgs plus a cfg whose UserRole is
// "user", so jumpToUserMsg can run without initTUI.
func setupChatView(t *testing.T, msgs []models.RoleMsg) *tview.TextView {
	t.Helper()
	oldTV, oldCfg := textView, cfg
	t.Cleanup(func() { textView, cfg = oldTV, oldCfg })

	cfg = &config.Config{UserRole: "user", AssistantRole: "assistant"}
	textView = tview.NewTextView().SetDynamicColors(true).SetRegions(true)
	textView.SetRect(0, 0, 80, testViewHeight)
	textView.SetText(chatToText(msgs, false))
	return textView
}

// shortTurnChat is a chat whose messages are each 3 rendered lines, so a turn
// plus the start of the next one fits in the viewport.
func shortTurnChat() []models.RoleMsg {
	body := "line one\nline two"
	return []models.RoleMsg{
		{Role: "user", Content: body},
		{Role: "assistant", Content: body},
		{Role: "user", Content: body},
		{Role: "assistant", Content: body},
		{Role: "user", Content: body},
	}
}

// headerRows maps message index to the rendered row its header lands on, with
// the same clamp to the last scrollable row that jumpToUserMsg applies.
func headerRows(t *testing.T, tv *tview.TextView) (map[int]int, int) {
	t.Helper()
	_, _, width, height := tv.GetInnerRect()
	spans, total := transcriptMsgSpans(tv.GetText(true), width)
	rows := make(map[int]int, len(spans))
	for _, s := range spans {
		rows[s.msgIdx] = s.lineStart
	}
	maxScroll := max(total-height, 0)
	for idx, row := range rows {
		rows[idx] = min(row, maxScroll)
	}
	return rows, total
}

// TestJumpToUserMsgStepsThroughUserMessages covers the remap: j lands on the
// next user message, k on the previous one, and the value reported is the
// message index rather than the ordinal of the user turn.
func TestJumpToUserMsgStepsThroughUserMessages(t *testing.T) {
	tv := setupChatView(t, shortTurnChat())
	rows, _ := headerRows(t, tv)
	tv.ScrollToBeginning()

	// msg 0 is already at the top of the view, so j goes to the next user turn
	// below it rather than re-selecting what is on screen.
	if got := jumpToUserMsg(1); got != 2 {
		t.Fatalf("first j: got msg %d, want 2", got)
	}
	if row, _ := tv.GetScrollOffset(); row != rows[2] {
		t.Fatalf("scroll row = %d, want %d (header of msg 2)", row, rows[2])
	}
	if got := jumpToUserMsg(1); got != 4 {
		t.Fatalf("second j: got msg %d, want 4", got)
	}
	// Nothing below the last user message.
	if got := jumpToUserMsg(1); got != -1 {
		t.Fatalf("j at the end: got msg %d, want -1", got)
	}
	// And back up.
	if got := jumpToUserMsg(-1); got != 2 {
		t.Fatalf("first k: got msg %d, want 2", got)
	}
	if got := jumpToUserMsg(-1); got != 0 {
		t.Fatalf("second k: got msg %d, want 0", got)
	}
	if got := jumpToUserMsg(-1); got != -1 {
		t.Fatalf("k at the top: got msg %d, want -1", got)
	}
}

// TestJumpToUserMsgSkipsNonUserTurns makes sure only the configured user role
// is a stop: the system prompt, assistant turns and tool output are jumped over.
func TestJumpToUserMsgSkipsNonUserTurns(t *testing.T) {
	tv := setupChatView(t, []models.RoleMsg{
		{Role: "system", Content: "you are a helpful assistant"},
		{Role: "assistant", Content: "a greeting nobody asked for"},
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello there"},
		{Role: "tool", Content: "some tool output"},
	})
	tv.ScrollToBeginning()

	if got := jumpToUserMsg(1); got != 2 {
		t.Fatalf("j: got msg %d, want 2 (only the user turn is a stop)", got)
	}
	if got := jumpToUserMsg(1); got != -1 {
		t.Fatalf("j past the last user msg: got %d, want -1", got)
	}
}

// TestJumpToUserMsgScrollsHeaderIntoView covers the point of the remap: the
// viewport is scrolled so the jumped-to message's header is the top visible row.
func TestJumpToUserMsgScrollsHeaderIntoView(t *testing.T) {
	tv := setupChatView(t, shortTurnChat())
	rows, _ := headerRows(t, tv)
	tv.ScrollToBeginning()

	for _, want := range []int{2, 4} {
		if got := jumpToUserMsg(1); got != want {
			t.Fatalf("got msg %d, want %d", got, want)
		}
		if row, _ := tv.GetScrollOffset(); row != rows[want] {
			t.Fatalf("msg %d: scroll row = %d, want %d (its header row)", want, row, rows[want])
		}
	}
}

// TestJumpToUserMsgWithNothingAboveOrBelow covers the ends of the chat: park the
// view on a user message's own row and neither direction re-selects it.
func TestJumpToUserMsgWithNothingAboveOrBelow(t *testing.T) {
	tv := setupChatView(t, shortTurnChat())
	rows, _ := headerRows(t, tv)

	// Parked exactly on msg 2's header row: j goes on to the next user turn.
	tv.ScrollTo(rows[2], 0)
	if got := jumpToUserMsg(1); got != 4 {
		t.Fatalf("j from msg 2's row: got msg %d, want 4", got)
	}
	// Parked on msg 2's row: k goes up to the previous user turn.
	tv.ScrollTo(rows[2], 0)
	if got := jumpToUserMsg(-1); got != 0 {
		t.Fatalf("k from msg 2's row: got msg %d, want 0", got)
	}
	// From the row of msg 0 there is nothing above at all.
	tv.ScrollTo(rows[0], 0)
	if got := jumpToUserMsg(-1); got != -1 {
		t.Fatalf("k from msg 0's row: got msg %d, want -1", got)
	}
}

// TestJumpToUserMsgNoUserTurnIsNoop covers the empty case: a chat with no user
// turn must neither scroll nor report an index.
func TestJumpToUserMsgNoUserTurnIsNoop(t *testing.T) {
	tv := setupChatView(t, []models.RoleMsg{
		{Role: "assistant", Content: "only the bot speaks"},
	})
	tv.ScrollToBeginning()
	if got := jumpToUserMsg(1); got != -1 {
		t.Fatalf("j: got %d, want -1", got)
	}
	if got := jumpToUserMsg(-1); got != -1 {
		t.Fatalf("k: got %d, want -1", got)
	}
	if row, _ := tv.GetScrollOffset(); row != 0 {
		t.Fatalf("scroll row = %d, want 0 (nothing to jump to)", row)
	}
}

// TestJumpToUserMsgEmptyTranscriptIsNoop covers the degraded states: a textView
// with no text, or no textView at all, must return "nothing to jump to" rather
// than panic.
func TestJumpToUserMsgEmptyTranscriptIsNoop(t *testing.T) {
	setupChatView(t, nil)
	if got := jumpToUserMsg(1); got != -1 {
		t.Fatalf("empty transcript: got %d, want -1", got)
	}
	oldTV := textView
	t.Cleanup(func() { textView = oldTV })
	textView = nil
	if got := jumpToUserMsg(1); got != -1 {
		t.Fatalf("nil textView: got %d, want -1", got)
	}
}

// TestJumpToUserMsgWrappedTranscript covers the width accounting: a message that
// soft-wraps over more rows than the viewport is tall must still be jumped to
// accurately, which is what the rendered-width counting is for.
func TestJumpToUserMsgWrappedTranscript(t *testing.T) {
	long := strings.Repeat("word ", 120) // wraps over many rows at width 80
	tv := setupChatView(t, []models.RoleMsg{
		{Role: "user", Content: long},
		{Role: "assistant", Content: "short answer"},
		{Role: "user", Content: "second question"},
	})
	rows, total := headerRows(t, tv)
	if total <= testViewHeight {
		t.Fatalf("test needs a transcript taller than the viewport, got %d rows", total)
	}
	tv.ScrollToBeginning()

	// The wrapped turn is on screen from the top, so j moves past the whole of
	// it to the next user message instead of stopping inside its body.
	if got := jumpToUserMsg(1); got != 2 {
		t.Fatalf("first j: got msg %d, want 2 (must skip the whole wrapped turn)", got)
	}
	if row, _ := tv.GetScrollOffset(); row != rows[2] {
		t.Fatalf("scroll row = %d, want %d (header of msg 2)", row, rows[2])
	}
}

// TestTranscriptKeyCaptureJumpsOnJK covers the binding itself: with the
// transcript focused j and k are consumed and move the view, while keys the
// handler does not bind are passed on so arrow scrolling keeps working.
func TestTranscriptKeyCaptureJumpsOnJK(t *testing.T) {
	tv := setupChatView(t, shortTurnChat())
	rows, _ := headerRows(t, tv)
	tv.ScrollToBeginning()

	if ev := transcriptKeyCapture(tcell.NewEventKey(tcell.KeyRune, 'j', tcell.ModNone)); ev != nil {
		t.Error("j should be consumed by the transcript handler")
	}
	if row, _ := tv.GetScrollOffset(); row != rows[2] {
		t.Fatalf("scroll row = %d, want %d after j", row, rows[2])
	}

	// k comes back to the user message above.
	if ev := transcriptKeyCapture(tcell.NewEventKey(tcell.KeyRune, 'k', tcell.ModNone)); ev != nil {
		t.Error("k should be consumed by the transcript handler")
	}
	if row, _ := tv.GetScrollOffset(); row != rows[0] {
		t.Fatalf("scroll row = %d, want %d (k returns to the first user message)", row, rows[0])
	}

	// Already at the first user message: k has nothing above it, so the view
	// stays put and the key is still consumed.
	if ev := transcriptKeyCapture(tcell.NewEventKey(tcell.KeyRune, 'k', tcell.ModNone)); ev != nil {
		t.Error("k should be consumed by the transcript handler")
	}
	if row, _ := tv.GetScrollOffset(); row != rows[0] {
		t.Fatalf("scroll row = %d, want %d: the first user message has nothing above it", row, rows[0])
	}

	// Keys the transcript does not bind must reach the TextView's own handler,
	// otherwise arrow scrolling would stop working.
	for _, k := range []tcell.Key{tcell.KeyUp, tcell.KeyDown, tcell.KeyPgDn, tcell.KeyHome} {
		if ev := transcriptKeyCapture(tcell.NewEventKey(k, 0, tcell.ModNone)); ev == nil {
			t.Errorf("key %v should pass through to the text view", k)
		}
	}
	if ev := transcriptKeyCapture(tcell.NewEventKey(tcell.KeyRune, 'q', tcell.ModNone)); ev == nil {
		t.Error("an unbound rune should pass through")
	}
}

// TestJumpKeysOnlyOnTranscript guards the remap boundary: j/k jump only in the
// transcript. The input box's own capture must pass runes straight through, so
// typing "just" or "ok" into a message still works.
func TestJumpKeysOnlyOnTranscript(t *testing.T) {
	tv := setupChatView(t, shortTurnChat())
	tv.ScrollToBeginning()

	for _, r := range []rune{'j', 'k'} {
		got := inputAreaKeyCapture(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
		if got == nil {
			t.Errorf("%q was swallowed in the input box, it must stay typable", r)
			continue
		}
		if got.Rune() != r {
			t.Errorf("%q was rewritten to %q in the input box", r, got.Rune())
		}
	}
	// Typing in the input box must not move the chat either.
	if row, _ := tv.GetScrollOffset(); row != 0 {
		t.Fatalf("scroll row = %d, want 0: typing in the input must not move the chat", row)
	}
	// Insert is still the paste binding the input box owns.
	if ev := inputAreaKeyCapture(tcell.NewEventKey(tcell.KeyInsert, 0, tcell.ModNone)); ev != nil {
		t.Error("Insert should still be consumed by the input box")
	}
}
