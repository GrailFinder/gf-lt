package main

import (
	"gf-lt/config"
	"os"
	"path/filepath"
	"testing"
)

// DumpRequestToFile should place request dumps next to the loaded config, not
// in the current working directory (the project being worked on).
func TestDumpRequestUsesConfigDir(t *testing.T) {
	origCfg := cfg
	dir := t.TempDir()
	cfg = &config.Config{ConfigDir: dir}
	t.Cleanup(func() { cfg = origCfg })

	dumpRequestToFile("http://example.test/v1/chat/completions", []byte(`{"hello":"world"}`), "secret-token", 500)

	entries, err := os.ReadDir(filepath.Join(dir, "dumps"))
	if err != nil {
		t.Fatalf("read dumps dir: %v", err)
	}
	bodyCount, curlCount := 0, 0
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			bodyCount++
		}
		if filepath.Ext(e.Name()) == ".curl" {
			curlCount++
		}
	}
	if bodyCount != 1 || curlCount != 1 {
		t.Fatalf("dumps entries = %d json, %d curl, want 1 each", bodyCount, curlCount)
	}
}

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
