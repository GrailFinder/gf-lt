package mission

import (
	"os"
	"testing"
	"time"
)

func TestMoveIssueWritesUpdatedStatus(t *testing.T) {
	dir := t.TempDir()
	mgr := NewIssueManager(dir)
	issue := &Issue{
		Version:   IssueVersion,
		ID:        "issue-1",
		Title:     "Test issue",
		Status:    StatusOpen,
		CreatedAt: time.Now().Add(-time.Hour),
		UpdatedAt: time.Now().Add(-time.Hour),
	}

	openPath := mgr.IssuePath(issue.ID, StatusOpen)
	if err := os.MkdirAll(mgr.StatusDir(StatusOpen), 0o755); err != nil {
		t.Fatalf("create open dir: %v", err)
	}
	if err := SaveIssue(issue, openPath); err != nil {
		t.Fatalf("save issue: %v", err)
	}
	before := issue.UpdatedAt

	if err := mgr.MoveIssue(issue.ID, StatusOpen, StatusInProgress); err != nil {
		t.Fatalf("MoveIssue: %v", err)
	}
	if _, err := os.Stat(openPath); !os.IsNotExist(err) {
		t.Errorf("old issue still exists at %s (err=%v)", openPath, err)
	}

	moved, err := LoadIssue(mgr.IssuePath(issue.ID, StatusInProgress))
	if err != nil {
		t.Fatalf("load moved issue: %v", err)
	}
	if moved.Status != StatusInProgress {
		t.Errorf("moved status = %q, want %q", moved.Status, StatusInProgress)
	}
	if !moved.UpdatedAt.After(before) {
		t.Errorf("moved UpdatedAt = %v, want after %v", moved.UpdatedAt, before)
	}
}
