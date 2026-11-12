package tools

import (
	"strings"
	"testing"
)

func TestStripBashPrefixKeepsShellQuotes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`python3 -c "print('hi')"`, `python3 -c "print('hi')"`},
		{`echo "hi"`, `echo "hi"`},
		{`"quoted command"`, `quoted command`},
		{`"a" "b"`, `"a" "b"`},
		{`"$HOME"/bin/foo "arg"`, `"$HOME"/bin/foo "arg"`},
		{`bash "echo hi"`, `echo hi`},
		{`bash ls`, `ls`},
		{`bash -c "echo hi"`, `bash -c "echo hi"`},
		{`bash --version`, `bash --version`},
	}
	for _, tc := range cases {
		if got := stripBashPrefix(tc.in); got != tc.want {
			t.Errorf("stripBashPrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRunCmdKeepsShellQuotes(t *testing.T) {
	out, err := runCmd(map[string]string{"command": `echo "hi"`})
	if err != nil {
		t.Fatalf("runCmd failed: %v (%s)", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "hi" {
		t.Fatalf("runCmd output = %q, want %q", got, "hi")
	}
}

func TestRunCmdGrepNoMatchKeepsEarlierOutput(t *testing.T) {
	out, err := runCmd(map[string]string{"command": `echo keep; grep definitely-not-there /dev/null`})
	if err != nil {
		t.Fatalf("grep no-match should not be a tool error: %v (%s)", err, out)
	}
	if !strings.Contains(string(out), "keep") {
		t.Fatalf("earlier output was lost: %q", out)
	}
	if !strings.Contains(string(out), "(grep: no matches)") {
		t.Fatalf("no-match marker missing: %q", out)
	}
}

func TestIsGrepNoMatch(t *testing.T) {
	cases := []struct {
		name     string
		command  string
		exitCode int
		output   string
		want     bool
	}{
		{"direct grep", "grep foo file.txt", 1, "", true},
		{"grep after pipe", "ls | grep foo", 1, "", true},
		{"pipe inside pattern", `grep 'a|b' file.txt`, 1, "", true},
		{"redirection", "grep foo file.txt 2>&1", 1, "", true},
		{"grep error", "grep foo file.txt", 2, "", false},
		{"grep with earlier output", "ls; grep foo file.txt", 1, "match\n", true},
		{"different exit", "grep foo file.txt", 0, "", false},
		{"last command is not grep", "ls | grep foo | head", 1, "", false},
		{"semicolon tail", "grep foo file.txt; echo done", 1, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isGrepNoMatch(tc.command, tc.exitCode); got != tc.want {
				t.Errorf("isGrepNoMatch(%q, %d, %q) = %v, want %v", tc.command, tc.exitCode, tc.output, got, tc.want)
			}
		})
	}
}

func TestChatToolGuideIncludesWorkingDirectory(t *testing.T) {
	prev := GetFSRoot()
	t.Cleanup(func() { SetFSRoot(prev) })
	SetFSRoot("/tmp/gf-lt-cwd-test")

	guide := ChatToolGuide()
	if !strings.Contains(guide, "Current working directory: /tmp/gf-lt-cwd-test") {
		t.Fatalf("tool guide should state the working directory:\n%s", guide)
	}
	if !strings.Contains(guide, "<tool_guide>") || !strings.Contains(guide, "</tool_guide>") {
		t.Error("tool guide markers must stay intact")
	}
}
