package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImportChatRejectsEmptyJSON(t *testing.T) {
	dir := t.TempDir()
	fpath := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(fpath, []byte("[]"), 0o644); err != nil {
		t.Fatalf("write test file: %v", err)
	}
	if err := importChat(fpath); err == nil {
		t.Fatal("importChat([]) should return an error, not panic")
	}
}
