package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/rivo/tview"
)

// writeTree builds a small directory tree for the completion tests and returns
// its root.
func writeTree(t *testing.T, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		full := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	return root
}

// pathsOf returns the matched paths in the order scanFiles ranked them.
func pathsOf(matches []fileCompletion) []string {
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		p := m.Path
		if m.Dir {
			p += "/"
		}
		out = append(out, p)
	}
	return out
}

// TestCompletionTokenOnlyStartsAtABoundary covers the trigger rule: an "@" in
// the middle of a word is prose, not a path reference, so no popup appears
// there. That is the difference from the old code, which took the last "@"
// anywhere and so fired on e-mail addresses.
func TestCompletionTokenOnlyStartsAtABoundary(t *testing.T) {
	cases := []struct {
		text    string
		cursor  int
		ok      bool
		filter  string
		comment string
	}{
		{"@ma", 3, true, "ma", "at the very start of the text"},
		{"hello @ma", 9, true, "ma", "after a space"},
		{"mail@example.com", 16, false, "", "e-mail address is not a path reference"},
		{"x@y @z", 6, true, "z", "the second, boundary-preceded @ still counts"},
		{"no at here", 10, false, "", "no @ at all"},
		{"(@src/foo", 9, true, "src/foo", "wrapped in a paren"},
		{"`@src/foo", 9, true, "src/foo", "wrapped in a backtick"},
		{"see @a.txt and @b", 17, true, "b", "the @ nearest the cursor wins"},
		{`@"my fi`, 7, true, "my fi", "open quote keeps the space inside the token"},
		{"", 0, false, "", "empty text"},
	}
	for _, tc := range cases {
		_, filter, ok := completionFilter(tc.text, tc.cursor)
		if ok != tc.ok {
			t.Errorf("%q at %d: ok = %v, want %v (%s)", tc.text, tc.cursor, ok, tc.ok, tc.comment)
			continue
		}
		if ok && filter != tc.filter {
			t.Errorf("%q at %d: filter = %q, want %q (%s)", tc.text, tc.cursor, filter, tc.filter, tc.comment)
		}
	}
}

// TestCompletionFilterMidText covers completing at the cursor rather than at the
// end of the buffer: the token found must be the one being typed, not the last
// one in the text.
func TestCompletionFilterMidText(t *testing.T) {
	text := "hi @main.go there"
	start, filter, ok := completionFilter(text, 10) // cursor after "@main.go"
	if !ok {
		t.Fatal("cursor inside a token should be completable")
	}
	if filter != "main.g" {
		t.Errorf("filter = %q, want %q", filter, "main.g")
	}
	if got := text[start:]; got[:8] != "@main.go" {
		t.Errorf("token starts at %d, got %q", start, got)
	}
}

// TestCompletionQuoting covers insertion: a path with a space has to stay one
// token, a directory keeps its trailing slash so the user can continue into it,
// and a file gets a trailing space so the next word can be typed.
func TestCompletionQuoting(t *testing.T) {
	cases := []struct {
		entry fileCompletion
		want  string
	}{
		{fileCompletion{Path: "main.go"}, "main.go "},
		{fileCompletion{Path: "my file.png"}, `"my file.png" `},
		{fileCompletion{Path: "cmd", Dir: true}, "cmd/"},
		{fileCompletion{Path: "my dir", Dir: true}, `"my dir/"`},
		{fileCompletion{Path: "dir/sub/main.go"}, "dir/sub/main.go "},
	}
	for _, tc := range cases {
		if got := tc.entry.insertion(); got != tc.want {
			t.Errorf("%q (dir=%v): insertion = %q, want %q", tc.entry.Path, tc.entry.Dir, got, tc.want)
		}
	}
}

// TestApplyCompletionReplacesOnlyTheToken covers the edit: the token is replaced
// in place, what follows the cursor survives, and the returned cursor sits after
// the inserted text.
func TestApplyCompletionReplacesOnlyTheToken(t *testing.T) {
	out, cursor := applyCompletion("hello @ma world", 9, fileCompletion{Path: "main.go"})
	if want := "hello main.go  world"; out != want {
		t.Errorf("text = %q, want %q", out, want)
	}
	if want := len("hello main.go "); cursor != want {
		t.Errorf("cursor = %d, want %d", cursor, want)
	}
	// An open quoted token is replaced whole, quotes included.
	out, cursor = applyCompletion(`see @"my fi`, 11, fileCompletion{Path: "my file.png"})
	if want := `see "my file.png" `; out != want {
		t.Errorf("quoted: text = %q, want %q", out, want)
	}
	if cursor != len(out) {
		t.Errorf("quoted: cursor = %d, want end of text %d", cursor, len(out))
	}
	// Outside a token the text is untouched.
	out, cursor = applyCompletion("mail@example.com", 16, fileCompletion{Path: "main.go"})
	if out != "mail@example.com" || cursor != 16 {
		t.Errorf("outside a token: %q at %d, want it unchanged", out, cursor)
	}
}

// TestApplyCompletionIsIdempotent covers accepting the same entry twice: the
// second accept must not paste a second copy, because the first accept leaves a
// space after the token and the token then ends at that boundary.
func TestApplyCompletionIsIdempotent(t *testing.T) {
	entry := fileCompletion{Path: "main.go"}
	first, cursor := applyCompletion("hi @ma", 6, entry)
	// Cursor is straight after the trailing space the first accept added.
	second, _ := applyCompletion(first, cursor, entry)
	if second != first {
		t.Errorf("re-accepting changed the text: %q -> %q", first, second)
	}
}

// TestScanFilesRanksBasenameMatchesFirst covers the ranking rule that motivated
// the change: a basename match anywhere in the tree has to beat a path-prefix
// match, so "@main" finds "cmd/main.go", which the old whole-path prefix test
// could not.
func TestScanFilesRanksBasenameMatchesFirst(t *testing.T) {
	root := writeTree(t,
		"main.go",
		"cmd/main.go",
		"internal/main.go",
		"internal/mainframe.go",
		"docs/readme.md",
		"assets/pictures/holiday.png",
	)
	for _, tc := range []struct {
		filter string
		want   string // best match, with a trailing slash for directories
	}{
		{"main", "main.go"},    // exact basename beats deeper ones
		{"main.go", "main.go"}, // exact whole basename
		{"maingo", "main.go"},  // fuzzy subsequence
		{"mainframe", "internal/mainframe.go"},
		{"holiday", "assets/pictures/holiday.png"},
		{"cmd", "cmd/"}, // directory prefix of a known tree
	} {
		got := pathsOf(scanFiles(root, tc.filter))
		if len(got) == 0 {
			t.Errorf("%q: no matches, want %q first", tc.filter, tc.want)
			continue
		}
		if got[0] != tc.want {
			t.Errorf("%q: best match = %q, want %q (all: %v)", tc.filter, got[0], tc.want, got)
		}
	}
}

// TestScanFilesSkipsHidden covers the hidden-file rule: dotfiles and dotdirs are
// not offered, so a popup is not filled with .git internals.
func TestScanFilesSkipsHidden(t *testing.T) {
	root := writeTree(t,
		"visible.go",
		".hidden.go",
		".git/config",
		".config/app.toml",
	)
	got := pathsOf(scanFiles(root, ""))
	for _, p := range got {
		if p[0] == '.' {
			t.Errorf("hidden entry offered: %q (all: %v)", p, got)
		}
	}
	if len(got) == 0 {
		t.Fatal("expected the visible file to be offered")
	}
}

// TestScanFilesRespectsTheResultCap covers the cap that replaces the old
// "first 50 entries in walk order" rule: results are bounded after ranking, so
// the best matches survive in a large tree instead of whatever os.ReadDir
// happened to return first.
func TestScanFilesRespectsTheResultCap(t *testing.T) {
	files := make([]string, 0, completionMaxEntries)
	for i := 0; i < completionMaxEntries; i++ {
		files = append(files, filepath.Join("bulk", "file"+strconv.Itoa(i)+".txt"))
	}
	root := writeTree(t, files...)
	got := scanFiles(root, "file")
	if len(got) > completionMaxResults {
		t.Fatalf("got %d matches, want at most %d", len(got), completionMaxResults)
	}
	if len(got) == 0 {
		t.Fatal("expected matches in a tree of files")
	}
}

// TestScanFilesCompletesRelativePathPrefix covers "@docs/wri": a filter with a
// directory part must resolve only that directory, even when an earlier sibling
// directory would exhaust the global tree-walk entry cap.
func TestScanFilesCompletesRelativePathPrefix(t *testing.T) {
	files := make([]string, 0, completionMaxEntries+1)
	for i := 0; i < completionMaxEntries+1; i++ {
		files = append(files, filepath.Join("aaa", "f"+strconv.Itoa(i)+".txt"))
	}
	files = append(files, "docs/writing_style.md", "docs/readme.md")
	root := writeTree(t, files...)

	got := pathsOf(scanFiles(root, "docs/wri"))
	if len(got) == 0 || got[0] != "docs/writing_style.md" {
		t.Fatalf("scanFiles(docs/wri) = %v, want docs/writing_style.md first", got)
	}
	if got := pathsOf(scanFiles(root, "docs/")); len(got) == 0 {
		t.Fatal("scanFiles(docs/) returned no entries")
	}
	if got := pathsOf(scanFiles(root, "missing/wri")); len(got) != 0 {
		t.Fatalf("scanFiles(missing/wri) = %v, want no matches", got)
	}
}

// TestScanFilesMissingDirIsEmpty covers the error path: a directory that does
// not exist must return no matches, not panic.
func TestScanFilesMissingDirIsEmpty(t *testing.T) {
	if got := scanFiles(filepath.Join(t.TempDir(), "nope"), "anything"); len(got) != 0 {
		t.Errorf("got %v, want no matches for a missing directory", pathsOf(got))
	}
}

// TestFileCompletionTargetRoundTrip covers the glue between the widget and the
// completion: reading the text and cursor out of the tview widgets and writing a
// completed text back leaves the widget holding what applyCompletion produced,
// with the cursor where the user can keep typing.
func TestFileCompletionTargetRoundTrip(t *testing.T) {
	oldArea, oldPages := textArea, pages
	t.Cleanup(func() { textArea, pages = oldArea, oldPages })

	textArea = tview.NewTextArea()
	textArea.SetText("look at @ma please", true)
	pages = nil // forces the no-TUI path: single match is taken, no popup
	// Put the cursor back inside the token (SetText with cursorAtTheEnd=true).
	textArea.Select(len("look at @ma"), len("look at @ma"))

	target := textAreaTarget()
	text, cursor := target.read()
	if want := len("look at @ma"); cursor != want {
		t.Fatalf("cursor = %d, want %d", cursor, want)
	}
	if _, filter, ok := completionFilter(text, cursor); !ok || filter != "ma" {
		t.Fatalf("completionFilter = (%q, %v), want (%q, true)", filter, ok, "ma")
	}
	newText, newCursor := applyCompletion(text, cursor, fileCompletion{Path: "main.go"})
	target.write(newText)
	if got := textArea.GetText(); got != newText {
		t.Fatalf("textArea holds %q, want %q", got, newText)
	}
	if newCursor != len("look at main.go ") {
		t.Fatalf("new cursor = %d, want %d", newCursor, len("look at main.go "))
	}
}

// TestIsSubsequenceHandlesNonASCII covers the rune comparison: a filter is
// matched character by character, so a multi-byte rune must not shift the
// comparison the way byte indexing would.
func TestIsSubsequenceHandlesNonASCII(t *testing.T) {
	cases := []struct {
		needle, haystack string
		want             bool
	}{
		{"srch", "searchfiles.go", true},
		{"ma", "main.go", true},
		{"main", "cmd/main.go", true},
		{"zz", "main.go", false},
		{"", "anything", true},
		{"é", "café.png", true},
		{"éx", "café.png", false},
		{"ü", "über.md", true},
	}
	for _, tc := range cases {
		if got := isSubsequence(tc.needle, tc.haystack); got != tc.want {
			t.Errorf("isSubsequence(%q, %q) = %v, want %v", tc.needle, tc.haystack, got, tc.want)
		}
	}
}

// TestShowFileCompletionInsertsSingleMatchImmediately covers the fast path: one
// match is written into the widget without any popup, and the text around the
// token is preserved.
func TestShowFileCompletionInsertsSingleMatchImmediately(t *testing.T) {
	oldArea, oldPages, oldApp := textArea, pages, app
	t.Cleanup(func() { textArea, pages, app = oldArea, oldPages, oldApp })
	pages, app = nil, nil // no TUI: the popup path cannot run, the match still lands
	textArea = tview.NewTextArea()
	textArea.SetText("open @uniq and go", true)
	textArea.Select(len("open @uniq"), len("open @uniq"))

	root := writeTree(t, "uniq.txt", "other.md")
	showFileCompletion(root, textAreaTarget())

	if got, want := textArea.GetText(), "open uniq.txt  and go"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}

// TestShowFileCompletionLeavesTextAloneWithoutAToken covers the guard: when the
// cursor is not in an "@..." token there is nothing to complete, so even a
// populated tree must not edit the text. This is what keeps an e-mail address
// from being rewritten on Tab.
func TestShowFileCompletionLeavesTextAloneWithoutAToken(t *testing.T) {
	oldArea, oldPages, oldApp := textArea, pages, app
	t.Cleanup(func() { textArea, pages, app = oldArea, oldPages, oldApp })
	pages, app = nil, nil
	textArea = tview.NewTextArea()
	textArea.SetText("write to mail@example.com", true)

	root := writeTree(t, "example.com", "mail")
	showFileCompletion(root, textAreaTarget())

	if got, want := textArea.GetText(), "write to mail@example.com"; got != want {
		t.Fatalf("text = %q, want it unchanged %q", got, want)
	}
}
