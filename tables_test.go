package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"gf-lt/models"

	"github.com/rivo/tview"
)

func TestShortDir(t *testing.T) {
	if got := shortDir("", 10); got != "?" {
		t.Errorf("empty dir: expected %q, got %q", "?", got)
	}
	long := "/home/someone/projects/very/deep/tree/gf-lt"
	got := shortDir(long, 12)
	if r := []rune(got); len(r) > 12 {
		t.Errorf("shortDir(%q, 12) = %q is longer than 12 runes", long, got)
	}
	if !strings.HasSuffix(got, "gf-lt") {
		t.Errorf("shortDir(%q, 12) = %q should keep the tail", long, got)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if got := shortDir(home+string(os.PathSeparator)+"projects", 40); !strings.HasPrefix(got, "~") {
			t.Errorf("expected home to collapse to ~, got %q", got)
		}
	}
}

// TestMakeChatTableDirFilter covers the F1 table's "started in this dir" column
// and the filter toggled with 'd'.
func TestMakeChatTableDirFilter(t *testing.T) {
	now := time.Now()
	chats := map[string]models.Chat{
		"1_a":   {ID: 1, Name: "1_a", Cwd: "/cur", Msgs: "[]", UpdatedAt: now},
		"2_a":   {ID: 2, Name: "2_a", Cwd: "/other", Msgs: "[]", UpdatedAt: now.Add(-time.Hour)},
		"3_old": {ID: 3, Name: "3_old", Cwd: "", Msgs: "[]", UpdatedAt: now.Add(-2 * time.Hour)},
	}

	all := makeChatTable(chats, "/cur", false, "")
	if all.GetRowCount() != len(chats)+1 {
		t.Fatalf("show all: expected %d rows, got %d", len(chats)+1, all.GetRowCount())
	}
	// Chats are ordered by UpdatedAt, newest first.
	if got := all.GetCell(1, 0).Text; got != "1_a" {
		t.Errorf("expected newest chat first, got %q", got)
	}
	// The dir column shows where the chat was started.
	if got := all.GetCell(1, 5).Text; got != "/cur" {
		t.Errorf("expected dir column %q, got %q", "/cur", got)
	}
	if got := all.GetCell(3, 5).Text; got != "?" {
		t.Errorf("expected untracked dir to render as %q, got %q", "?", got)
	}
	// The filter status and the key legend live in the bar under the table (a
	// table's own title is erased by its cell borders).
	if got := chatTableScope("/cur", false); got != "all dirs" {
		t.Errorf("unexpected scope when showing all dirs: %q", got)
	}
	if got := chatTableScope("/cur", true); !strings.Contains(got, "only chats started in /cur") {
		t.Errorf("unexpected scope when filtering by dir: %q", got)
	}
	if got := chatTableKeys("/cur", false); !strings.Contains(got, "d") ||
		!strings.Contains(got, "only chats started in this dir") ||
		!strings.Contains(got, "close") {
		t.Errorf("key legend does not explain the keys: %q", got)
	}

	only := makeChatTable(chats, "/cur", true, "")
	if only.GetRowCount() != 2 {
		t.Fatalf("filtered: expected header + 1 chat, got %d rows", only.GetRowCount())
	}
	if got := only.GetCell(1, 0).Text; got != "1_a" {
		t.Errorf("filtered: expected %q, got %q", "1_a", got)
	}
	if got := chatTableKeys("/cur", true); !strings.Contains(got, "back to all dirs") {
		t.Errorf("key legend should offer the way back: %q", got)
	}
	// The page is a table plus a status/key bar, so the hints survive the toggle.
	page := makeChatPage(chats, "/cur", true, "")
	if n := page.GetItemCount(); n != 2 {
		t.Fatalf("expected chat table + key bar, got %d items", n)
	}
	bar, ok := page.GetItem(1).(*tview.TextView)
	if !ok {
		t.Fatalf("expected the key bar to be a TextView, got %T", page.GetItem(1))
	}
	if got := bar.GetText(true); !strings.Contains(got, "back to all dirs") {
		t.Errorf("key bar out of sync with the filter: %q", got)
	}
	if title := bar.GetTitle(); !strings.Contains(title, "chats (1)") ||
		!strings.Contains(title, "only chats started in /cur") {
		t.Errorf("bar should carry the status (count + scope): %q", title)
	}

	// A cursor on a chat that survives the filter stays on that chat.
	kept := makeChatTable(chats, "/cur", false, "2_a")
	if row, _ := kept.GetSelection(); row != 2 {
		t.Errorf("expected cursor on row 2, got %d", row)
	}

	// A filter that matches nothing still explains itself instead of showing an
	// empty table.
	empty := makeChatTable(map[string]models.Chat{
		"2_a": {ID: 2, Name: "2_a", Cwd: "/other", Msgs: "[]", UpdatedAt: now},
	}, "/cur", true, "")
	if empty.GetRowCount() != 2 {
		t.Fatalf("empty filter: expected header + notice row, got %d rows", empty.GetRowCount())
	}
	if got := empty.GetCell(1, 0).Text; !strings.Contains(got, "no chats started in") {
		t.Errorf("expected a notice row, got %q", got)
	}
}

// TestChatTableColumnsScrollable guards the F1 table's horizontal reachability.
//
// The table has 13 columns, and the chat name, preview and started-in dir used to
// be unbounded. On real data they measured 19 + 135 + 30 chars and the table
// asked for 321 columns; tview only scrolls to keep the *selected* column on
// screen and can never reveal a column wider than the viewport, so the offset
// stayed at 0 and the action columns (load/rename/.../import json) were
// unreachable on an ordinary terminal. The caps in chatColMaxWidth keep the table
// narrow enough that walking right actually draws the last column.
func TestChatTableColumnsScrollable(t *testing.T) {
	// Three 43-char user messages is what getChatSummary produces at its widest.
	long := strings.Repeat("a", 43)
	msgs := `[{"role":"user","content":"` + long + `"},` +
		`{"role":"user","content":"` + long + `"},` +
		`{"role":"user","content":"` + long + `"}]`
	now := time.Now()
	chats := map[string]models.Chat{
		"266_CodingAssistant": {
			ID: 266, Name: "266_CodingAssistant", Msgs: msgs,
			Cwd:       "/home/grail/projects/plays/goplays/gf-lt",
			CreatedAt: now, UpdatedAt: now,
		},
	}

	tbl := makeChatTable(chats, "/home/grail/projects/plays/goplays/gf-lt", false, "")

	// The invariant that makes horizontal scrolling work is per-column, not
	// total: tview can reveal any column that is narrower than the viewport, but
	// a single column wider than the viewport pins the offset at 0 forever. So
	// every column must stay comfortably narrow.
	const maxColumnWidth = 40
	for c := 0; c < tbl.GetColumnCount(); c++ {
		cell := tbl.GetCell(1, c)
		if cell == nil {
			continue
		}
		w := len([]rune(cell.Text))
		if cell.MaxWidth > 0 && w > cell.MaxWidth {
			w = cell.MaxWidth
		}
		if w > maxColumnWidth {
			t.Errorf("column %d (%q) is %d chars wide; a column wider than the "+
				"terminal pins tview's horizontal offset at 0, which hides every "+
				"column after it", c, tbl.GetCell(0, c).Text, w)
		}
	}

	// The specific columns that used to blow the width up must be capped.
	for _, c := range []int{0, 1, 5} {
		if cell := tbl.GetCell(1, c); cell != nil && cell.MaxWidth == 0 {
			t.Errorf("column %d (%s) has no width cap", c, tbl.GetCell(0, c).Text)
		}
	}
}
