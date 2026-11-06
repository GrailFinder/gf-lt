package main

import (
	"testing"

	"gf-lt/models"
)

// stripThinkingFromMsg must not mutate its input: the same message objects live
// in chatBody and are persisted to storage, so stripping in place used to erase
// thinking from chat history on the first API call.
func TestStripThinkingDoesNotMutate(t *testing.T) {
	old := cfg.StripThinkingFromAPI
	cfg.StripThinkingFromAPI = true
	defer func() { cfg.StripThinkingFromAPI = old }()

	body := []models.RoleMsg{
		{Role: "assistant", Content: "<think>reasoning here</think>\n\nthe answer"},
	}
	original := body[0].Content

	// filterMessagesForCurrentCharacter returns the same slice when char specific
	// context is off, so this mirrors what llm.go does.
	filtered, _ := filterMessagesForCurrentCharacter(body)
	stripped := stripThinkingFromMsg(&filtered[0])

	if got := stripped.GetText(); got != "the answer" {
		t.Errorf("stripped text = %q, want %q", got, "the answer")
	}
	if body[0].Content != original {
		t.Errorf("original mutated: got %q, want %q", body[0].Content, original)
	}
}

func TestStripThinkingKeepsUserAndToolMessages(t *testing.T) {
	old := cfg.StripThinkingFromAPI
	cfg.StripThinkingFromAPI = true
	defer func() { cfg.StripThinkingFromAPI = old }()

	for _, role := range []string{cfg.UserRole, cfg.ToolRole, "system"} {
		msg := models.RoleMsg{Role: role, Content: "<think>example</think>\nhi"}
		got := stripThinkingFromMsg(&msg)
		if got.GetText() != msg.Content {
			t.Errorf("role %q was stripped: %q", role, got.GetText())
		}
	}
}

func TestStripThinkingRespectsConfig(t *testing.T) {
	old := cfg.StripThinkingFromAPI
	cfg.StripThinkingFromAPI = false
	defer func() { cfg.StripThinkingFromAPI = old }()

	msg := models.RoleMsg{Role: "assistant", Content: "<think>kept</think>\nanswer"}
	if got := stripThinkingFromMsg(&msg).GetText(); got != msg.Content {
		t.Errorf("thinking stripped while disabled: %q", got)
	}
}

// multimodal messages hold their text in ContentParts; stripping must not
// disturb the images or alias the original parts.
func TestStripThinkingMultimodal(t *testing.T) {
	old := cfg.StripThinkingFromAPI
	cfg.StripThinkingFromAPI = true
	defer func() { cfg.StripThinkingFromAPI = old }()

	msg := models.NewMultimodalMsg("assistant", []any{
		models.TextContentPart{Type: "text", Text: "<think>t</think>\nhello"},
		models.ImageContentPart{Type: "image_url"},
	})
	stripped := stripThinkingFromMsg(&msg)

	if got := stripped.GetText(); got != "hello" {
		t.Errorf("stripped text = %q, want %q", got, "hello")
	}
	if got := msg.GetText(); got != "<think>t</think>\nhello" {
		t.Errorf("original text mutated: %q", got)
	}
	if len(stripped.ContentParts) != 2 {
		t.Fatalf("image part lost: %d parts", len(stripped.ContentParts))
	}
}

// A resume round (proactive nudge, Alt+T continue) merges the reply into the
// last assistant message, which already holds the injected think block. The
// StoreThinking policy must apply on that path too — it used to be applied only
// to fresh (non-resume) messages, so a nudge's thinking was always persisted.
func TestApplyThinkingStorageResumeRound(t *testing.T) {
	setTestCfg(t)
	off, on := false, true

	merged := "<think>\nhmm, it's quiet...\n</think>\nthe reply"
	cfg.StoreThinking = &off
	if got := applyThinkingStorage(merged); got != "the reply" {
		t.Errorf("StoreThinking=false kept thinking on a resume round: %q", got)
	}

	cfg.StoreThinking = &on
	if got := applyThinkingStorage(merged); got != merged {
		t.Errorf("StoreThinking=true stripped thinking: %q", got)
	}
}

// The nudge's injected block must be removable for the API, i.e. it has to be a
// real think block rather than pseudo think//think markers.
func TestNudgeThinkBlockStrippedForAPI(t *testing.T) {
	setTestCfg(t)
	old := cfg.StripThinkingFromAPI
	cfg.StripThinkingFromAPI = true
	defer func() { cfg.StripThinkingFromAPI = old }()

	req := nudgeRequest("hmm", "think")
	msg := *req.Inject
	if got := stripThinkingFromMsg(&msg).GetText(); got != "" {
		t.Errorf("nudge thought reached the API: %q", got)
	}
}
