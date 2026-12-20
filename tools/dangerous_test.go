package tools

import (
	"gf-lt/config"
	"gf-lt/models"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestConfirmationDoesNotBlockWithoutAConsumer is the regression test for the
// CLI-mode hang: RequestConfirmation used to do an unguarded channel send
// followed by a blocking receive, and nothing drains ConfirmChan outside the
// TUI. `gf-lt --cli` asking for an `rm` wedged the process until it was killed.
func TestConfirmationDoesNotBlockWithoutAConsumer(t *testing.T) {
	UnregisterConfirmConsumer()
	if HasConfirmConsumer() {
		t.Fatal("no consumer should be registered in a test")
	}

	type answer struct {
		approved bool
		outcome  ConfirmOutcome
	}
	done := make(chan answer, 1)
	go func() {
		approved, outcome := RequestConfirmation(ConfirmRequest{ToolName: "bash", Command: "rm -rf /"})
		done <- answer{approved, outcome}
	}()

	select {
	case got := <-done:
		if got.approved {
			t.Error("with no consumer available, the answer must be deny")
		}
		if got.outcome != ConfirmNoConsumer {
			t.Errorf("outcome = %s, want no_consumer", got.outcome)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("DEADLOCK: RequestConfirmation blocked with no consumer")
	}
}

func TestConfirmationDeniesWhenConsumerIsGone(t *testing.T) {
	// Simulate a UI that registered and then died: the request must time out
	// rather than park forever. Uses a short-lived stand-in for the timeout by
	// draining nothing and relying on the non-blocking send path.
	RegisterConfirmConsumer()
	UnregisterConfirmConsumer()

	done := make(chan bool, 1)
	go func() {
		approved, _ := RequestConfirmation(ConfirmRequest{ToolName: "bash", Command: "rm x"})
		done <- approved
	}()
	select {
	case approved := <-done:
		if approved {
			t.Error("a vanished consumer must not approve")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RequestConfirmation blocked after the consumer went away")
	}
}

func TestConfirmationAnswersThroughAChannel(t *testing.T) {
	RegisterConfirmConsumer()
	defer UnregisterConfirmConsumer()
	go func() {
		req := <-ConfirmChan
		req.Result <- true
	}()
	approved, outcome := RequestConfirmation(ConfirmRequest{ToolName: "bash", Command: "rm x"})
	if !approved {
		t.Error("an approving consumer should let the command through")
	}
	if outcome != ConfirmApproved {
		t.Errorf("outcome = %s, want approved", outcome)
	}
}

// TestConfirmationOutcomes covers the paths that used to be indistinguishable:
// a timeout, a busy prompt queue and a human "No" all reported "a human did not
// approve this command", which made the log useless for diagnosis.
func TestConfirmationOutcomes(t *testing.T) {
	t.Run("denied by user", func(t *testing.T) {
		RegisterConfirmConsumer()
		defer UnregisterConfirmConsumer()
		go func() {
			req := <-ConfirmChan
			req.Result <- false
		}()
		approved, outcome := RequestConfirmation(ConfirmRequest{ToolName: "bash", Command: "rm x"})
		if approved || outcome != ConfirmDeniedByUser {
			t.Fatalf("got (%v, %s), want (false, denied_by_user)", approved, outcome)
		}
	})

	t.Run("ui busy", func(t *testing.T) {
		RegisterConfirmConsumer()
		defer UnregisterConfirmConsumer()
		// A prompt is already in the queue and nobody is draining it.
		ConfirmChan <- ConfirmRequest{ToolName: "bash", Command: "pending"}
		defer func() { <-ConfirmChan }()
		approved, outcome := RequestConfirmation(ConfirmRequest{ToolName: "bash", Command: "rm x"})
		if approved || outcome != ConfirmUIBusy {
			t.Fatalf("got (%v, %s), want (false, ui_busy)", approved, outcome)
		}
	})

	t.Run("timeout withdraws the prompt", func(t *testing.T) {
		orig := ConfirmTimeout
		ConfirmTimeout = 100 * time.Millisecond
		defer func() { ConfirmTimeout = orig }()
		RegisterConfirmConsumer()
		defer UnregisterConfirmConsumer()

		withdrawn := make(chan struct{})
		go func() {
			req := <-ConfirmChan
			// The UI shows the prompt and waits; the tool gives up first.
			<-req.Withdraw
			close(withdrawn)
		}()
		approved, outcome := RequestConfirmation(ConfirmRequest{ToolName: "bash", Command: "rm x"})
		if approved || outcome != ConfirmTimedOut {
			t.Fatalf("got (%v, %s), want (false, timeout)", approved, outcome)
		}
		select {
		case <-withdrawn:
		case <-time.After(2 * time.Second):
			t.Fatal("the prompt was not withdrawn on timeout")
		}
	})

	t.Run("interrupt cancels the wait", func(t *testing.T) {
		RegisterConfirmConsumer()
		defer UnregisterConfirmConsumer()

		shown := make(chan ConfirmRequest, 1)
		go func() {
			req := <-ConfirmChan
			shown <- req
			// No answer: the request must be withdrawn by the interrupt.
		}()
		go func() {
			<-shown
			CancelPendingConfirmation()
		}()
		approved, outcome := RequestConfirmation(ConfirmRequest{ToolName: "bash", Command: "rm x"})
		if approved || outcome != ConfirmCancelled {
			t.Fatalf("got (%v, %s), want (false, cancelled)", approved, outcome)
		}
	})
}

// TestConfirmDenialReason pins that each outcome says what actually happened.
func TestConfirmDenialReason(t *testing.T) {
	cases := []struct {
		outcome ConfirmOutcome
		want    string
	}{
		{ConfirmDeniedByUser, "the user declined"},
		{ConfirmNoConsumer, "no interactive user"},
		{ConfirmUIBusy, "already waiting on screen"},
		{ConfirmTimedOut, "nobody answered"},
		{ConfirmCancelled, "cancelled (interrupt)"},
	}
	for _, tc := range cases {
		got := confirmDenialReason("rm (delete file)", tc.outcome)
		if !strings.Contains(got, tc.want) {
			t.Errorf("confirmDenialReason(%s) = %q, want it to contain %q", tc.outcome, got, tc.want)
		}
		if strings.Contains(got, "a human did not approve") {
			t.Errorf("outcome %s still reports the old blanket message: %q", tc.outcome, got)
		}
	}
}

// listVetoed / listConfirmed ask the two lists directly, one parsed segment at a
// time. Testing the lists separately matters: with no consumer registered both
// lists end up refusing, so asserting on EnforceCommandPolicy alone cannot tell a
// veto from an unattended confirmation.
func listVetoed(t *testing.T, command string) bool {
	t.Helper()
	for _, seg := range ParseChain(command) {
		if argv := tokenize(seg.Raw); len(argv) > 0 {
			if _, ok := vetoCommand(argv); ok {
				return true
			}
		}
	}
	return false
}

func listConfirmed(t *testing.T, command string) bool {
	t.Helper()
	for _, seg := range ParseChain(command) {
		if argv := tokenize(seg.Raw); len(argv) > 0 {
			if _, ok := confirmCommand(argv); ok {
				return true
			}
		}
	}
	return false
}

func TestVetoListAppliesInEveryMode(t *testing.T) {
	// A veto needs no human, so it must hold with no consumer registered -
	// this is the property mission mode depends on.
	cases := []string{
		"rm -rf /",
		"rm -rf $HOME",
		"rm -rf /etc",
		"rm /usr/lib/thing",
		"rm -rf .",
		"mkfs.ext4 /dev/sda1",
		"dd if=/dev/zero of=/dev/sda",
		"shutdown -h now",
		"reboot",
		"chmod -R 777 /etc",
		"chown -R nobody /usr",
		"git push --force",
		"git push -f origin main",
		"git -C /tmp/repo push --force",
		"git --git-dir=/x/.git push --force",
		"git push --delete origin main",
		"git clean -f",
	}
	for _, c := range cases {
		if !listVetoed(t, c) {
			t.Errorf("should be vetoed in every mode: %q", c)
		}
	}
}

func TestVetoMatchesThroughChainsAndIndirection(t *testing.T) {
	// The old implementation prefix-matched the raw string, so anything that
	// was not the very first token walked past it. These are not exotic
	// escapes - they are how compound commands are written.
	UnregisterConfirmConsumer()

	cases := []string{
		"  rm -rf /",                  // leading whitespace
		"echo hi && rm -rf /",         // second segment
		"cd /tmp && rm -rf /",         // second segment, after cd
		"true; mkfs.ext4 /dev/sda1",   // semicolon separator
		"git log && git push --force", // second git segment
		"cd /repo; git push -f origin main",
	}
	for _, c := range cases {
		if !listVetoed(t, c) {
			t.Errorf("bypass of the veto list: %q", c)
		}
	}
}

func TestVetoLeavesLegitimateWorkAlone(t *testing.T) {
	// The whole point of splitting the lists is that unattended operation still
	// works. If ordinary workspace commands get vetoed, the split is useless.
	UnregisterConfirmConsumer()

	cases := []string{
		"rm -rf node_modules",
		"rm build/tmp.o",
		"git push",
		"git reset --hard HEAD~1",
		"git clean -n",
		"chmod -R 755 ./scripts",
		"go build ./...",
		"grep -r pattern .",
		"dd if=a.img of=b.img", // in-workspace dd is confirm-only, not vetoed
	}
	for _, c := range cases {
		if listVetoed(t, c) {
			t.Errorf("legitimate command was vetoed: %q", c)
		}
	}

	// The confirm list still covers the irreversible-in-principle subset, so a
	// human is asked in the TUI even for these.
	confirmOnly := []string{
		"rm -rf node_modules",
		"git push",
		"git reset --hard HEAD~1",
		"chmod -R 755 ./scripts",
		"dd if=a.img of=b.img",
	}
	for _, c := range confirmOnly {
		if !listConfirmed(t, c) {
			t.Errorf("expected a confirmation for %q, got none", c)
		}
	}

	// ...and ordinary work is not nagged about.
	for _, c := range []string{"go build ./...", "grep -r pattern .", "git status", "ls"} {
		if listVetoed(t, c) || listConfirmed(t, c) {
			t.Errorf("ordinary command should not be gated: %q", c)
		}
	}
}

func TestVetoRespectsAllowOutOfRoot(t *testing.T) {
	if cfg == nil {
		t.Skip("no config")
	}
	prev := cfg.FSAllowOutOfRoot
	cfg.FSAllowOutOfRoot = true
	defer func() { cfg.FSAllowOutOfRoot = prev }()
	UnregisterConfirmConsumer()

	// With the escape hatch on, leaving the root is the user's explicit choice;
	// the veto is about not destroying the machine, not about the workspace.
	if listVetoed(t, "rm -rf /tmp/some-scratch-dir") {
		t.Error("FSAllowOutOfRoot should relax the workspace check")
	}
	// ...but system paths stay refused regardless: that is not a workspace rule.
	if !listVetoed(t, "rm -rf /etc") {
		t.Error("system paths must stay vetoed even with FSAllowOutOfRoot")
	}
}

func TestConfirmListIsAdvisoryWithNoHuman(t *testing.T) {
	// With nobody to ask, a confirm-list command is refused - but it is refused
	// as a denial, not a crash and not a hang.
	UnregisterConfirmConsumer()
	err := EnforceCommandPolicy("bash", "rm notes.txt")
	if err == nil {
		t.Fatal("rm with no consumer should be denied")
	}
	if !strings.Contains(err.Error(), "no interactive user") {
		t.Errorf("the denial should say why: %v", err)
	}
}

func TestPolicyDoesNotFireOnOtherTools(t *testing.T) {
	if err := EnforceCommandPolicy("read", "rm -rf /"); err != nil {
		t.Errorf("policy should only apply to bash, got %v", err)
	}
	if err := EnforceCommandPolicy("bash", ""); err != nil {
		t.Errorf("empty command should be left to argument validation: %v", err)
	}
}

func TestBashToolRefusesVetoedCommand(t *testing.T) {
	// End-to-end through the tool: the model gets a denial it can read and act
	// on, not a crash and not an executed command.
	UnregisterConfirmConsumer()
	out, err := CallToolWithAgent("bash", map[string]string{"command": "rm -rf /"})
	if err == nil {
		t.Fatalf("expected a denial, got: %s", out)
	}
	if models.ErrorCodeOf(err) != models.CodeDenied {
		t.Errorf("expected denied, got %s", models.ErrorCodeOf(err))
	}
	if !strings.Contains(string(out), "[tool_error: denied]") {
		t.Errorf("model should see a rendered denial, got: %s", out)
	}
	if models.IsFailure(err) {
		t.Error("a veto must not count against the mission failure budget")
	}
}

func TestDeniedCommandDoesNotTouchTheFilesystem(t *testing.T) {
	UnregisterConfirmConsumer()
	dir := t.TempDir()
	prev := GetFSRoot()
	SetFSRoot(dir)
	defer SetFSRoot(prev)

	victim := filepath.Join(dir, "precious.txt")
	if err := os.WriteFile(victim, []byte("keep me"), 0644); err != nil {
		t.Fatal(err)
	}
	// A relative path stays inside the root, so this one is confirm-only, and
	// with no consumer it must still not run.
	if _, err := CallToolWithAgent("bash", map[string]string{"command": "rm " + victim}); err == nil {
		t.Fatal("expected the delete to be refused")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("a refused command must not have run: %v", err)
	}
}

// TestAutoApproveDeleteDirs pins the escape hatch for scratch directories:
// rm operands strictly inside a configured directory skip the confirmation
// prompt, while anything else (or an ambiguous shell expansion) still asks.
func TestAutoApproveDeleteDirs(t *testing.T) {
	prev := cfg
	cfg = &config.Config{
		FilePickerDir:         "/tmp",
		AutoApproveDeleteDirs: []string{"/tmp"},
	}
	defer func() { cfg = prev }()

	autoApproved := []string{
		"rm /tmp/file",
		"rm -f /tmp/file",
		"rm -rf /tmp/some/dir",
		"rm /tmp/a /tmp/b",
		"rm -- /tmp/-weird",
		"rm /tmp/../tmp/file",
		"rm sub/file", // resolves under FilePickerDir (/tmp)
		"rm -rf /tmp/a && rm /tmp/b",
	}
	for _, c := range autoApproved {
		if listConfirmed(t, c) {
			t.Errorf("should be auto-approved: %q", c)
		}
	}

	stillConfirmed := []string{
		"rm /etc/passwd",
		"rm /tmp/file /etc/passwd", // one operand outside is enough
		"rm /tmp",                  // the allowed dir itself is not inside it
		"rm -rf /tmp/",
		"rm /tmp/../etc/passwd",
		"rm /tmp/{x,/etc/passwd}",
		"rm /tmp/$TARGET",
		"rm /tmp/file*",
		"rm /tmp2/file", // prefix must be a path boundary
		"rm",            // no operands
	}
	for _, c := range stillConfirmed {
		if !listConfirmed(t, c) {
			t.Errorf("should still require confirmation: %q", c)
		}
	}

	// The veto tier runs before the auto-approval, so even an overly broad
	// allowlist cannot delete system paths unattended.
	cfg.AutoApproveDeleteDirs = []string{"/etc"}
	UnregisterConfirmConsumer()
	if err := EnforceCommandPolicy("bash", "rm /etc/passwd"); err == nil {
		t.Error("system path must remain vetoed despite AutoApproveDeleteDirs")
	}
}

func TestAutoApproveDeleteDirsDisabledByDefault(t *testing.T) {
	prev := cfg
	cfg = &config.Config{FilePickerDir: "/tmp"}
	defer func() { cfg = prev }()

	if !listConfirmed(t, "rm /tmp/file") {
		t.Error("without AutoApproveDeleteDirs, rm under /tmp must still ask")
	}
}

func TestYOLOBypassesCommandPolicy(t *testing.T) {
	prev := cfg
	cfg = &config.Config{YOLO: true}
	defer func() { cfg = prev }()
	UnregisterConfirmConsumer()

	for _, c := range []string{
		"rm -rf /",
		"rm /etc/passwd",
		"rm notes.txt",
		"sudo ls",
		"git push --force",
		"mkfs.ext4 /dev/sda1",
	} {
		if err := EnforceCommandPolicy("bash", c); err != nil {
			t.Errorf("YOLO should allow %q, got %v", c, err)
		}
	}

	// Off by default: the veto applies again.
	cfg.YOLO = false
	if err := EnforceCommandPolicy("bash", "rm -rf /"); err == nil {
		t.Error("without YOLO, the veto must still apply")
	}
}
