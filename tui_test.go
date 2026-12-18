package main

import (
	"gf-lt/models"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// TestResizeTextAreaPinsScrollOffset covers the "expanding input swallows its
// first line" bug: tview's TextArea scrolls itself when the cursor moves below
// its bottom row, and that offset survived the box growing to fit the text, so
// the first line stayed hidden above the viewport.
func TestResizeTextAreaPinsScrollOffset(t *testing.T) {
	oldFlex, oldBottomFlex, oldTextArea, oldSize := flex, bottomFlex, textArea, bottomFlexSize
	t.Cleanup(func() {
		flex, bottomFlex, textArea, bottomFlexSize = oldFlex, oldBottomFlex, oldTextArea, oldSize
	})

	flex = tview.NewFlex().SetDirection(tview.FlexRow)
	textArea = tview.NewTextArea()
	bottomFlex = tview.NewFlex().SetDirection(tview.FlexColumn).
		AddItem(textArea, 0, 1, true)
	bottomFlexSize = 4
	flex.AddItem(bottomFlex, bottomFlexSize, 0, true)

	// Enough room that the input is never clamped to the screen height.
	flex.SetRect(0, 0, 80, 40)
	textArea.SetRect(0, 0, 80, bottomFlexSize)

	textArea.SetText("first line\nsecond line\nthird line", true)
	// This is what the TextArea does on Enter once the cursor leaves the box.
	textArea.SetOffset(1, 0)

	if !resizeTextArea() {
		t.Fatal("resizeTextArea reported no change, expected the box to grow")
	}
	if want := 5; bottomFlexSize != want {
		t.Fatalf("bottomFlexSize = %d, want %d", bottomFlexSize, want)
	}
	if row, column := textArea.GetOffset(); row != 0 || column != 0 {
		t.Fatalf("text area offset = (%d,%d), want (0,0) so the first line stays in view", row, column)
	}
}

// TestResizeTextAreaKeepsOffsetWhenClamped makes sure the internal scroll that
// keeps the cursor visible is left alone once the input hits its height cap.
func TestResizeTextAreaKeepsOffsetWhenClamped(t *testing.T) {
	oldFlex, oldBottomFlex, oldTextArea, oldSize := flex, bottomFlex, textArea, bottomFlexSize
	t.Cleanup(func() {
		flex, bottomFlex, textArea, bottomFlexSize = oldFlex, oldBottomFlex, oldTextArea, oldSize
	})

	flex = tview.NewFlex().SetDirection(tview.FlexRow)
	textArea = tview.NewTextArea()
	bottomFlex = tview.NewFlex().SetDirection(tview.FlexColumn).
		AddItem(textArea, 0, 1, true)
	bottomFlexSize = 4
	flex.AddItem(bottomFlex, bottomFlexSize, 0, true)

	// Ten visible rows: the input is capped at 40-4 = 36 rows here.
	flex.SetRect(0, 0, 80, 10)
	textArea.SetRect(0, 0, 80, bottomFlexSize)

	text := ""
	for i := 0; i < 40; i++ {
		text += "line\n"
	}
	textArea.SetText(text, true)
	textArea.SetOffset(5, 0)

	resizeTextArea()
	if row, _ := textArea.GetOffset(); row != 5 {
		t.Fatalf("text area row offset = %d, want 5 (scroll must survive while clamped)", row)
	}
}

// TestLivePanelTail keeps the live panel bounded: thinking shows a header plus
// its last rows, and a streaming reply keeps only its tail.
func TestLivePanelTail(t *testing.T) {
	tail := livePanelDisplayLines(livePanelThinking, "a\nb\nc\nd\ne", 80)
	if len(tail) == 0 || !strings.Contains(tail[0], "thinking>") {
		t.Fatalf("thinking panel missing header: %v", tail)
	}
	if len(tail) != liveThinkingTailRows+1 {
		t.Fatalf("thinking rows = %d, want %d", len(tail), liveThinkingTailRows+1)
	}
	if !strings.Contains(tail[len(tail)-1], "e") {
		t.Fatalf("thinking tail does not end at latest line: %v", tail)
	}
	reply := livePanelDisplayLines(livePanelResponse, "1\n2\n3\n4\n5\n6\n7\n8\n9\n10", 80)
	if len(reply) != liveResponseMaxRows {
		t.Fatalf("response rows = %d, want %d", len(reply), liveResponseMaxRows)
	}
	if reply[len(reply)-1] != "10" {
		t.Fatalf("response tail = %v, want latest line 10", reply)
	}
}

// TestResizeLiveViewFitsContent checks the flex row for the active panel grows
// and collapses with its rendered tail.
func TestResizeLiveViewFitsContent(t *testing.T) {
	oldFlex, oldLive := flex, liveView
	oldKind, oldText, oldHeight := livePanelKind, livePanelText, livePanelLastHeight
	t.Cleanup(func() {
		flex, liveView = oldFlex, oldLive
		livePanelKind, livePanelText, livePanelLastHeight = oldKind, oldText, oldHeight
	})
	liveView = tview.NewTextView().SetDynamicColors(true).SetWrap(true)
	flex = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(tview.NewTextView(), 0, 1, false)
	addLiveViewToFlex()
	flex.SetRect(0, 0, 80, 30)
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatalf("simulation screen: %v", err)
	}
	defer screen.Fini()
	screen.SetSize(80, 30)
	livePanelKind, livePanelText = livePanelThinking, "line one\nline two"
	resizeLiveView(80, 30)
	flex.Draw(screen)
	if _, _, _, h := liveView.GetRect(); h != 3 {
		t.Fatalf("live panel height = %d, want header + 2 rows", h)
	}
	livePanelKind, livePanelText = "", ""
	resizeLiveView(80, 30)
	flex.Draw(screen)
	if _, _, _, h := liveView.GetRect(); h != 0 {
		t.Fatalf("cleared live panel height = %d, want 0", h)
	}
}

// TestStatusLineResizesToContent verifies the status line only takes the rows
// its current text needs: one row in chat mode, two when it has a second line
// or wraps.
func TestStatusLineResizesToContent(t *testing.T) {
	oldFlex, oldStatus, oldVisible := flex, statusLineWidget, positionVisible
	t.Cleanup(func() {
		flex, statusLineWidget, positionVisible = oldFlex, oldStatus, oldVisible
	})
	positionVisible = true
	statusLineWidget = tview.NewTextView().SetDynamicColors(true)
	chatView := tview.NewTextView()
	flex = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(chatView, 0, 1, false)

	draw := func(width, height int) {
		screen := tcell.NewSimulationScreen("UTF-8")
		if err := screen.Init(); err != nil {
			t.Fatalf("simulation screen: %v", err)
		}
		defer screen.Fini()
		screen.SetSize(width, height)
		flex.SetRect(0, 0, width, height)
		flex.Draw(screen)
	}

	statusLineWidget.SetText("help | chat | API")
	flex.AddItem(statusLineWidget, statusLineDesiredHeight(), 0, false)
	draw(80, 30)
	if _, _, _, h := statusLineWidget.GetRect(); h != 1 {
		t.Errorf("one-line status height = %d, want 1", h)
	}

	statusLineWidget.SetText("help | chat | API\nwriting as user | bot will write as assistant")
	flex.ResizeItem(statusLineWidget, statusLineDesiredHeight(), 0)
	draw(80, 30)
	if _, _, _, h := statusLineWidget.GetRect(); h != 2 {
		t.Errorf("two-line status height = %d, want 2", h)
	}

	// A long single-line status wraps on a narrow terminal.
	statusLineWidget.SetText("help | chat | tool use | model | skip LLM resp | API | writing as user | bot will write as assistant")
	resizeStatusLine(30, 30)
	draw(30, 30)
	if _, _, _, h := statusLineWidget.GetRect(); h < 2 {
		t.Errorf("wrapped status height = %d, want at least 2", h)
	}
}

// TestMakeKeyedPage covers the shared wrapper used by the pages that have to
// explain their keys: the table keeps the space, the bar carries status + keys.
func TestMakeKeyedPage(t *testing.T) {
	table := tview.NewTable().SetBorders(true)
	page := makeKeyedPage(table, "code blocks (2)", "[yellow]Enter[white]: copy", 3)
	if n := page.GetItemCount(); n != 2 {
		t.Fatalf("expected body + bar, got %d items", n)
	}
	if page.GetItem(0) != table {
		t.Error("the body must be the first item, so it gets the focus")
	}
	bar, ok := page.GetItem(1).(*tview.TextView)
	if !ok {
		t.Fatalf("expected a TextView bar, got %T", page.GetItem(1))
	}
	if got := bar.GetTitle(); !strings.Contains(got, "code blocks (2)") {
		t.Errorf("bar title = %q, want the status", got)
	}
	if got := bar.GetText(true); !strings.Contains(got, "Enter: copy") {
		t.Errorf("bar text = %q, want the key legend", got)
	}
}

// TestPageOwnsKeys covers the Esc routing: while a full-screen page is open, Esc
// must reach that page (it closes itself) instead of the main Esc binding, which
// would send the input box contents to the LLM from behind the page.
func TestPageOwnsKeys(t *testing.T) {
	oldPages := pages
	t.Cleanup(func() { pages = oldPages })

	// Nothing initialised yet (unit tests run without initTUI).
	pages = nil
	if pageOwnsKeys() {
		t.Fatal("no pages: nothing should own the keys")
	}

	pages = tview.NewPages()
	if pageOwnsKeys() {
		t.Fatal("no page added: nothing should own the keys")
	}
	pages.AddPage("main", tview.NewBox(), true, true)
	if pageOwnsKeys() {
		t.Fatal("the main page must not own the keys")
	}

	// The chat table and other full-screen pages close themselves on Esc.
	pages.AddPage(historyPage, tview.NewBox(), true, true)
	if !pageOwnsKeys() {
		t.Fatal("an open full-screen page must own the keys")
	}

	// A toast is a transient overlay: it must not swallow the main bindings, but
	// Esc should dismiss it (see frontToastName).
	toast := toastPagePrefix + "123"
	pages.AddPage(toast, tview.NewBox(), true, true)
	if pageOwnsKeys() {
		t.Fatal("a toast overlay must not own the keys")
	}
	if got := frontToastName(); got != toast {
		t.Fatalf("frontToastName() = %q, want %q", got, toast)
	}

	pages.RemovePage(toast)
	if got := frontToastName(); got != "" {
		t.Fatalf("no toast: frontToastName() = %q, want empty", got)
	}
	if !pageOwnsKeys() {
		t.Fatal("the chat page is in front again and must own the keys")
	}
}

// TestHelpPageClosesOnEsc covers the F12 page: Esc used to be swallowed by the
// page's own capture (only 'x' closed it), and before the Esc routing it hit the
// global send-message binding.
func TestHelpPageClosesOnEsc(t *testing.T) {
	oldPages := pages
	t.Cleanup(func() { pages = oldPages })

	pages = tview.NewPages()
	pages.AddPage("main", tview.NewBox(), true, true)
	pages.AddPage(helpPage, tview.NewBox(), true, true)

	if ev := helpKeyCapture(tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone)); ev != nil {
		t.Error("Esc should be consumed by the help page")
	}
	if pages.HasPage(helpPage) {
		t.Error("Esc should close the help page")
	}

	// Scrolling keys still reach the text view.
	pages.AddPage(helpPage, tview.NewBox(), true, true)
	for _, k := range []tcell.Key{tcell.KeyPgDn, tcell.KeyUp, tcell.KeyHome} {
		if ev := helpKeyCapture(tcell.NewEventKey(k, 0, tcell.ModNone)); ev == nil {
			t.Errorf("key %v should pass through to the text view", k)
		}
	}
	if ev := helpKeyCapture(tcell.NewEventKey(tcell.KeyRune, 'j', tcell.ModNone)); ev == nil {
		t.Error("j should pass through to the text view")
	}
	// Unrelated keys are swallowed so global bindings cannot fire behind it.
	if ev := helpKeyCapture(tcell.NewEventKey(tcell.KeyF2, 0, tcell.ModNone)); ev != nil {
		t.Error("other keys should be swallowed while help is open")
	}
	if !pages.HasPage(helpPage) {
		t.Error("the help page should still be open")
	}
	if ev := helpKeyCapture(tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModNone)); ev != nil {
		t.Error("x should be consumed")
	}
	if pages.HasPage(helpPage) {
		t.Error("x should close the help page")
	}
}

// TestEnqueueChatRoundNeverBlocks covers the deadlock that froze the TUI: the
// queue holds one request, and chatRound re-enqueues a continuation from inside
// the goroutine that is supposed to drain it. A blocking send there hangs the
// whole program as soon as the user queued a message mid-round.
func TestEnqueueChatRoundNeverBlocks(t *testing.T) {
	// A local queue of the same depth: the real chatRoundChan is drained by the
	// watcher that init() starts, which would race a fullness assertion.
	queue := make(chan *models.ChatRoundReq, 1)
	done := make(chan bool, 1)
	go func() {
		first := enqueueRound(queue, &models.ChatRoundReq{Role: "user"})
		second := enqueueRound(queue, &models.ChatRoundReq{Role: "assistant"}) // queue is full now
		done <- first && !second
	}()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("expected first enqueue to succeed and second to be dropped")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("enqueueRound blocked on a full queue")
	}
	<-queue // drain
}

// TestTTSSignalsNeverBlock covers the Freeze-on-F6 path: the orator only reads
// these channels between Speak() calls, and Speak is a blocking HTTP POST plus
// playback, so a plain send parks the caller (the event goroutine) for as long
// as the speech server takes.
func TestTTSSignalsNeverBlock(t *testing.T) {
	// Fill both one-slot channels so every signal has to be dropped.
	select {
	case TTSFlushChan <- true:
	default:
	}
	select {
	case TTSDoneChan <- true:
	default:
	}
	done := make(chan struct{})
	go func() {
		signalTTSFlush()
		signalTTSFlush()
		signalTTSDone()
		signalTTSDone()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("TTS signal helpers blocked on a full channel")
	}
	// Leave the channels as we found them.
	for len(TTSFlushChan) > 0 {
		<-TTSFlushChan
	}
	for len(TTSDoneChan) > 0 {
		<-TTSDoneChan
	}
}

func TestTruncateToRuneBoundary(t *testing.T) {
	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"under limit", "abc", 10, "abc"},
		{"exact limit", "abc", 3, "abc"},
		{"ascii cut", "abcdef", 4, "abcd"},
		// "é" is two bytes; cutting at 2 would split it.
		{"multi-byte cut", "aéé", 2, "a"},
		{"multi-byte fits", "aéé", 3, "aé"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateToRuneBoundary(tc.in, tc.max)
			if got != tc.want {
				t.Errorf("truncateToRuneBoundary(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("result is not valid UTF-8: %q", got)
			}
		})
	}
}

// TestAnswerConfirmNeverBlocks covers the modal's answer path: the channel holds
// one answer, so a second keypress (or one arriving after the request was
// withdrawn) has no listener. A blocking send on the tview event goroutine there
// is a frozen UI.
func TestAnswerConfirmNeverBlocks(t *testing.T) {
	clearConfirmResultTarget(nil)
	if answerConfirm(true) {
		t.Fatal("answerConfirm reported delivery with no prompt installed")
	}

	ch := make(chan bool, 1)
	setConfirmResultTarget(ch)
	defer clearConfirmResultTarget(ch)

	if !answerConfirm(true) {
		t.Fatal("first answer should be delivered")
	}
	done := make(chan bool, 1)
	go func() { done <- answerConfirm(false) }() // buffer is full now
	select {
	case delivered := <-done:
		if delivered {
			t.Fatal("second answer reported delivery but the channel was full")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("answerConfirm blocked on a full answer channel")
	}
	if got := <-ch; !got {
		t.Fatal("the first answer was not the one delivered")
	}
}

// TestSpinnerTitleShowsToolWhileRunning covers the gap where botRespMode has
// been cleared but a tool is running: the title must be the tool spinner, not
// "input".
func TestSpinnerTitleShowsToolWhileRunning(t *testing.T) {
	cases := []struct {
		name      string
		botBusy   bool
		toolBusy  bool
		wantTitle string
	}{
		{"tool only", false, true, "⠋ tool"},
		{"bot only", true, false, "⠋ assistant (F6 to interrupt)"},
		{"both", true, true, "⠋ tool"},
		{"idle", false, false, "input"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := spinnerTitle("⠋", "assistant", tc.botBusy, tc.toolBusy); got != tc.wantTitle {
				t.Errorf("spinnerTitle(%v, %v) = %q, want %q", tc.botBusy, tc.toolBusy, got, tc.wantTitle)
			}
		})
	}
}
