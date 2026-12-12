package main

import (
	"strings"
	"testing"
)

// TestRenderMarkdownHeadersStylesAndIndents: a heading loses its hashes and
// gains a bold style plus an indent that nests deeper levels.
func TestRenderMarkdownHeadersStylesAndIndents(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		// Levels 2..6: dropped hashes, deepening indent, distinct styles.
		{"## Title", "[white::b]Title[-:-:-]"},
		{"### Title", "  [yellow::b]Title[-:-:-]"},
		{"#### Title", "    [orange::b]Title[-:-:-]"},
		{"##### Title", "      [green::b]Title[-:-:-]"},
		{"###### Title", "        [turquoise::b]Title[-:-:-]"},
		// Up to three leading spaces and extra inner spacing are allowed.
		{"   ## Indented", "[white::b]Indented[-:-:-]"},
		{"##   Spaced   ", "[white::b]Spaced[-:-:-]"},
		// Optional closing hashes are stripped.
		{"## Closed ##", "[white::b]Closed[-:-:-]"},
		{"### Title ######", "  [yellow::b]Title[-:-:-]"},
	}
	for _, tt := range tests {
		if got := renderMarkdownHeaders(tt.in); got != tt.want {
			t.Errorf("renderMarkdownHeaders(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestRenderMarkdownHeadersLeavesOtherLinesAlone: the pass must not touch text
// that only looks like markdown. A single "# " is shell-comment syntax, and
// tool output is mostly shell comments, so h1 is deliberately not styled.
func TestRenderMarkdownHeadersLeavesOtherLinesAlone(t *testing.T) {
	untouched := []string{
		"# apt install foo",       // shell comment in tool output
		"# --- Local audio ---",   // section header of a pasted Makefile
		"#!/bin/sh",               // shebang
		"#1 priority",             // no space after the hash
		"#######  too many",       // 7 hashes
		"plain text",              // nothing to do
		"| ## | column |",         // table cell containing hashes
		"[yellow::b]Title[-:-:-]", // already styled (renderer's own output)
		"(1) <user>: hello",       // message header
		"",                        // blank line
	}
	for _, in := range untouched {
		if got := renderMarkdownHeaders(in); got != in {
			t.Errorf("renderMarkdownHeaders(%q) = %q, want it unchanged", in, got)
		}
	}
}

// TestRenderMarkdownHeadersSkipsFencedCode: a '#' comment inside a fenced block
// is code, not a heading.
func TestRenderMarkdownHeadersSkipsFencedCode(t *testing.T) {
	in := "```sh\n# not a heading\n## also not\n```\n## real heading"
	got := renderMarkdownHeaders(in)
	if !strings.Contains(got, "# not a heading") || !strings.Contains(got, "## also not") {
		t.Errorf("code fence contents were restyled:\n%s", got)
	}
	if !strings.Contains(got, "[white::b]real heading[-:-:-]") {
		t.Errorf("heading after the fence was not styled:\n%s", got)
	}
}

// TestRenderMarkdownHeadersIdempotent: colorText re-reads the text view, so a
// second pass must not stack tags or re-indent.
func TestRenderMarkdownHeadersIdempotent(t *testing.T) {
	in := "## Title\n### Nested"
	once := renderMarkdownHeaders(in)
	twice := renderMarkdownHeaders(once)
	if once != twice {
		t.Errorf("not idempotent:\nonce:  %q\ntwice: %q", once, twice)
	}
}

// TestStyleChatTextHeading: the heading survives the inline passes and keeps
// its style across inline markup inside the line.
func TestStyleChatTextHeading(t *testing.T) {
	got := styleChatText("## Fix `main.go` now\nbody text")
	if !strings.HasPrefix(got, "[white::b]Fix ") {
		t.Errorf("heading start = %q, want a bold white heading", got)
	}
	if strings.Contains(got, "##") {
		t.Errorf("hashes left in output: %q", got)
	}
	// The inline backtick styling still applies inside the heading.
	if !strings.Contains(got, "[pink::i]main.go") {
		t.Errorf("inline code inside heading not styled: %q", got)
	}
	// And the plain body line is still there.
	if !strings.Contains(got, "\nbody text") {
		t.Errorf("body line lost: %q", got)
	}
}

// TestStyleChatTextShellCommentNotStyled: tool output full of shell comments
// must not turn into a wall of headings.
func TestStyleChatTextShellCommentNotStyled(t *testing.T) {
	got := styleChatText("$ ./script\n# install deps\n# build it")
	if strings.Contains(got, "[white::b]") || strings.Contains(got, "[yellow::b]") {
		t.Errorf("shell comments were styled as headings: %q", got)
	}
}

// TestHeadingInsideThinkNotStyled: thinking blocks are rendered as one italic
// blob, so a "#" inside them must not be turned into a heading line.
func TestHeadingInsideThinkNotStyled(t *testing.T) {
	in := "<think>\n## not a heading\n# nope\n</think>\n## real heading"
	got := styleChatText(in)
	if !strings.Contains(got, "## not a heading") {
		t.Errorf("heading inside think block was restyled:\n%s", got)
	}
	if !strings.Contains(got, "[white::b]real heading[-:-:-]") {
		t.Errorf("real heading not styled:\n%s", got)
	}
}

// TestRenderMarkdownHeadersIdempotentWithStyledFence: colorText re-reads the
// text view, where a code fence already carries a "[red::i]" prefix from the
// code-block pass. The fence must still be recognised, or every "#" inside the
// block would turn into a heading on the next redraw.
func TestRenderMarkdownHeadersIdempotentWithStyledFence(t *testing.T) {
	cases := []string{
		"[red::i]```\n## not a heading\n# no\n```\n## real",
		"[-:-:-][white::b]already[-:-:-]\n## fresh",
	}
	for _, in := range cases {
		one := renderMarkdownHeaders(in)
		if two := renderMarkdownHeaders(one); one != two {
			t.Errorf("in:   %q\none:  %q\ntwo:  %q", in, one, two)
		}
	}
	if got := renderMarkdownHeaders(cases[0]); !strings.Contains(got, "## not a heading") {
		t.Errorf("styled fence hid the block, heading inside was restyled:\n%s", got)
	}
}
