package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gf-lt/config"
	"gf-lt/models"
	"gf-lt/pngmeta"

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

// TestStoredCardPathKeepsCardsPortable: a card rewritten by "update card" must
// not record an absolute path from this machine, but the "sysprompts/foo.json"
// shape it was written with. Paths outside SysDir are left alone.
func TestStoredCardPathKeepsCardsPortable(t *testing.T) {
	oldCfg := cfg
	t.Cleanup(func() { cfg = oldCfg })
	cfg = &config.Config{SysDir: "/home/someone/.config/gf-lt/sysprompts"}

	got := storedCardPath("/home/someone/.config/gf-lt/sysprompts/coding_assistant.json")
	if want := "sysprompts/coding_assistant.json"; got != want {
		t.Errorf("storedCardPath = %q, want %q", got, want)
	}

	outside := "/tmp/loose-card.json"
	if got := storedCardPath(outside); got != outside {
		t.Errorf("card outside SysDir: storedCardPath = %q, want %q", got, outside)
	}
}

// TestWriteCardFileJSONKeepsRecordedPathPortable covers the round trip: the file
// on disk keeps a relative "filepath", while the in-memory card keeps pointing
// at the real file, so the next reload and rewrite still work from anywhere.
func TestWriteCardFileJSONKeepsRecordedPathPortable(t *testing.T) {
	oldCfg := cfg
	t.Cleanup(func() { cfg = oldCfg })
	sysDir := t.TempDir()
	cfg = &config.Config{SysDir: sysDir, UserRole: "user"}

	fpath := filepath.Join(sysDir, "portable.json")
	cc := &models.CharCard{
		ID:        models.ComputeCardID("Portable", "sysprompts/portable.json"),
		Role:      "Portable",
		SysPrompt: "You are Portable.",
		FirstMsg:  "Hi user!",
		FilePath:  fpath,
	}
	if err := writeCardFile(cc, "user"); err != nil {
		t.Fatalf("writeCardFile: %v", err)
	}

	raw, err := os.ReadFile(fpath)
	if err != nil {
		t.Fatalf("read card: %v", err)
	}
	if strings.Contains(string(raw), sysDir) {
		t.Errorf("card file records the absolute SysDir path:\n%s", raw)
	}
	if !strings.Contains(string(raw), filepath.Base(sysDir)+"/portable.json") &&
		!strings.Contains(string(raw), "portable.json") {
		t.Errorf("card file lost its filepath, got:\n%s", raw)
	}

	// The in-memory card is untouched: it still names the real file.
	if cc.FilePath != fpath {
		t.Errorf("in-memory FilePath = %q, want %q", cc.FilePath, fpath)
	}

	// And it reloads with the same ID, so chats stay attached.
	back, err := pngmeta.ReadCardJson(fpath, "user")
	if err != nil {
		t.Fatalf("ReadCardJson: %v", err)
	}
	if back.ID != cc.ID {
		t.Errorf("ID after reload = %q, want %q", back.ID, cc.ID)
	}
	if back.FilePath != fpath {
		t.Errorf("FilePath after reload = %q, want %q", back.FilePath, fpath)
	}
}

// TestCardReloadWorksOutsideSysDirParent is the reported failure: gf-lt started
// in a directory that has no sysprompts/, while the cards come from SysDir. The
// card recorded "sysprompts/foo.json", so reloading it resolved that relative
// path against the launch directory and failed with "no such file or
// directory" (or, started inside the checkout, silently reloaded a different
// copy of the card). Both go through the same "new_chat_from_card" path here.
func TestCardReloadWorksOutsideSysDirParent(t *testing.T) {
	oldCfg, oldWD := cfg, ""
	if wd, err := os.Getwd(); err == nil {
		oldWD = wd
	}
	t.Cleanup(func() {
		cfg = oldCfg
		if oldWD != "" {
			_ = os.Chdir(oldWD)
		}
	})

	root := t.TempDir()
	sysDir := filepath.Join(root, "cfg", "sysprompts")
	if err := os.MkdirAll(sysDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	elsewhere := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// A card written the way the bundled ones are: relative recorded filepath.
	fpath := writeCard(t, sysDir, "test_agent.json", "sysprompts/test_agent.json")

	cfg = &config.Config{SysDir: sysDir, UserRole: "user"}
	if err := os.Chdir(elsewhere); err != nil {
		t.Fatalf("chdir: %v", err)
	}

	cards, err := pngmeta.ReadDirCards(sysDir, "user", discardLogger())
	if err != nil {
		t.Fatalf("ReadDirCards: %v", err)
	}
	if len(cards) != 1 {
		t.Fatalf("got %d cards, want 1", len(cards))
	}
	cc := cards[0]

	// This is what "new_chat_from_card" does with the card it found.
	reloaded, err := pngmeta.ReadCardFile(cc.FilePath, "user")
	if err != nil {
		t.Fatalf("reload from %q (cwd %q) failed: %v", cc.FilePath, elsewhere, err)
	}
	if reloaded.Role != "TestAgent" {
		t.Errorf("Role = %q, want TestAgent", reloaded.Role)
	}

	// And what "update card" does: rewrite the card in place.
	reloaded.SysPrompt = "You are TestAgent helping user."
	if err := writeCardFile(reloaded, "user"); err != nil {
		t.Fatalf("writeCardFile from cwd %q: %v", elsewhere, err)
	}
	if _, err := os.Stat(fpath); err != nil {
		t.Errorf("card file gone after rewrite: %v", err)
	}
	again, err := pngmeta.ReadCardJson(fpath, "user")
	if err != nil {
		t.Fatalf("ReadCardJson after rewrite: %v", err)
	}
	if again.ID != cc.ID {
		t.Errorf("ID changed across rewrite: %q -> %q", cc.ID, again.ID)
	}
}

// writeCard writes a JSON card into dir, recording recordedPath as its filepath.
func writeCard(t *testing.T, dir, name, recordedPath string) string {
	t.Helper()
	card := models.CharCard{
		Role:       "TestAgent",
		SysPrompt:  "You are {{char}} helping {{user}}.",
		FirstMsg:   "Hi {{user}}!",
		FilePath:   recordedPath,
		Characters: []string{"TestAgent", "user"},
	}
	data, err := json.MarshalIndent(card, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	fpath := filepath.Join(dir, name)
	if err := os.WriteFile(fpath, data, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return fpath
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
