package main

import (
	"strings"
	"testing"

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

	// A toast is a transient overlay: it must not swallow the main bindings.
	pages.AddPage("toast-123", tview.NewBox(), true, true)
	if pageOwnsKeys() {
		t.Fatal("a toast overlay must not own the keys")
	}
}
