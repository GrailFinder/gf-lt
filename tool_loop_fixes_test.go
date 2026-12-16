package main

import (
	"bytes"
	"gf-lt/config"
	"gf-lt/models"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSendMsgToLLMKeepsToolArgsFromFinishChunk(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// The model streams a tool call by index, then puts the last argument
		// delta and finish_reason together in the same chunk.
		io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"bash","arguments":"{\"command\":\"sed -n 1,60p "}}]},"finish_reason":null}]}`+"\n\n")
		io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"docs/stage-rule.md\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	origCfg, origLogger, origParser, origChatBody, origCalls := cfg, logger, chunkParser, chatBody, lastCompletedToolCalls
	t.Cleanup(func() {
		cfg, logger, chunkParser, chatBody, lastCompletedToolCalls = origCfg, origLogger, origParser, origChatBody, origCalls
	})
	cfg = &config.Config{
		ChatAPI:             srv.URL + "/v1/chat/completions",
		CurrentAPI:          srv.URL + "/v1/chat/completions",
		CLIMode:             true,
		APIMaxRetries:       retryIntPtr(0),
		APIRetryBaseDelayMs: retryIntPtr(1),
		APIRetryMaxDelayMs:  retryIntPtr(1),
	}
	logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	chatBody = &models.ChatBody{Model: "test", Stream: true, Messages: []models.RoleMsg{{Role: "user", Content: "hi"}}}
	chunkParser = LCPChat{}
	lastCompletedToolCalls = nil

	for len(chunkChan) > 0 {
		<-chunkChan
	}
	select {
	case <-streamDone:
	default:
	}

	go sendMsgToLLM(bytes.NewReader([]byte(`{}`)))
	deadline := time.After(3 * time.Second)
loop:
	for {
		select {
		case <-chunkChan:
		case <-streamDone:
			break loop
		case <-deadline:
			t.Fatal("timed out waiting for sendMsgToLLM")
		}
	}
	for len(chunkChan) > 0 {
		<-chunkChan
	}

	if len(lastCompletedToolCalls) != 1 {
		t.Fatalf("completed tool calls = %d, want 1", len(lastCompletedToolCalls))
	}
	args := lastCompletedToolCalls[0].FuncCall.Args
	if !strings.Contains(args, `"command"`) || !strings.Contains(args, `docs/stage-rule.md`) {
		t.Fatalf("tool args truncated or missing: %q", args)
	}
}

func TestSendMsgToLLMIgnoresSSEKeepAlive(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, ": keep-alive\n\n")
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":null}]}`+"\n\n")
		io.WriteString(w, ": keep-alive\n\n")
		io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	origCfg, origLogger, origParser, origChatBody := cfg, logger, chunkParser, chatBody
	t.Cleanup(func() {
		cfg, logger, chunkParser, chatBody = origCfg, origLogger, origParser, origChatBody
	})
	cfg = &config.Config{
		ChatAPI:             srv.URL + "/v1/chat/completions",
		CurrentAPI:          srv.URL + "/v1/chat/completions",
		CLIMode:             true,
		APIMaxRetries:       retryIntPtr(0),
		APIRetryBaseDelayMs: retryIntPtr(1),
		APIRetryMaxDelayMs:  retryIntPtr(1),
	}
	logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	chatBody = &models.ChatBody{Model: "test", Stream: true, Messages: []models.RoleMsg{{Role: "user", Content: "hi"}}}
	chunkParser = LCPChat{}

	for len(chunkChan) > 0 {
		<-chunkChan
	}
	select {
	case <-streamDone:
	default:
	}

	go sendMsgToLLM(bytes.NewReader([]byte(`{}`)))
	var out strings.Builder
	deadline := time.After(3 * time.Second)
loop:
	for {
		select {
		case c := <-chunkChan:
			out.WriteString(c)
		case <-streamDone:
			break loop
		case <-deadline:
			t.Fatal("timed out waiting for sendMsgToLLM")
		}
	}
	if !strings.Contains(out.String(), "ok") {
		t.Fatalf("streamed output = %q, want ok", out.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("server calls = %d, want 1 (keep-alive must not abort stream)", calls.Load())
	}
}

func TestExecuteOneToolCallAppendsErrorResponseForInvalidArgs(t *testing.T) {
	oldCfg, oldBody, oldOut := cfg, chatBody, outputHandler
	t.Cleanup(func() { cfg, chatBody, outputHandler = oldCfg, oldBody, oldOut })
	cfg = &config.Config{UserRole: "user", ToolRole: "tool", AssistantRole: "assistant"}
	chatBody = &models.ChatBody{}
	outputHandler = &SilentOutputHandler{}

	tc := models.ToolCall{
		ID:       "call_bad",
		Type:     "function",
		FuncCall: models.ToolCallFunction{Name: "bash", Args: `{"command": "sed -n 1,60p docs/stage-rule`},
	}
	executeOneToolCall(tc)

	if len(chatBody.Messages) != 1 {
		t.Fatalf("messages = %d, want 1 error tool response", len(chatBody.Messages))
	}
	msg := chatBody.Messages[0]
	if msg.Role != "tool" || msg.ToolCallID != "call_bad" {
		t.Fatalf("unexpected error response: %+v", msg)
	}
	if !strings.Contains(msg.Content, "[tool_error: invalid_args]") {
		t.Fatalf("error response missing code: %q", msg.Content)
	}
}

func TestToolLoopGuardStopsRepeatedBatch(t *testing.T) {
	oldGuard := toolLoopGuard
	t.Cleanup(func() { toolLoopGuard = oldGuard })
	toolLoopGuard.Reset()

	calls := []models.ToolCall{{
		ID:       "call_loop",
		Type:     "function",
		FuncCall: models.ToolCallFunction{Name: "bash", Args: `{"command":"true"}`},
	}}
	if toolLoopGuard.shouldStop(calls) {
		t.Fatal("first batch should not stop")
	}
	if toolLoopGuard.shouldStop(calls) {
		t.Fatal("second batch should not stop")
	}
	if !toolLoopGuard.shouldStop(calls) {
		t.Fatal("third identical batch should stop the loop")
	}
	toolLoopGuard.Reset()
	if toolLoopGuard.shouldStop(calls) {
		t.Fatal("reset guard should not stop the next batch")
	}
	// Order of calls in a batch is normalized.
	twoA := []models.ToolCall{
		{FuncCall: models.ToolCallFunction{Name: "bash", Args: `{"command":"a"}`}},
		{FuncCall: models.ToolCallFunction{Name: "read", Args: `{"path":"x"}`}},
	}
	twoB := []models.ToolCall{
		{FuncCall: models.ToolCallFunction{Name: "read", Args: `{"path":"x"}`}},
		{FuncCall: models.ToolCallFunction{Name: "bash", Args: `{"command":"a"}`}},
	}
	toolLoopGuard.Reset()
	toolLoopGuard.shouldStop(twoA)
	if !toolLoopGuard.shouldStop(twoB) && toolBatchKey(twoA) != toolBatchKey(twoB) {
		t.Fatalf("batch keys differ: %q vs %q", toolBatchKey(twoA), toolBatchKey(twoB))
	}
}

func TestEnsureToolCallShape(t *testing.T) {
	tc := ensureToolCallShape(models.ToolCall{FuncCall: models.ToolCallFunction{Name: "bash"}})
	if tc.ID == "" {
		t.Fatal("ID was not generated")
	}
	if tc.Type != "function" {
		t.Fatalf("Type = %q, want function", tc.Type)
	}
	tc = ensureToolCallShape(models.ToolCall{})
	if tc.FuncCall.Name != "unknown" {
		t.Fatalf("Name = %q, want unknown", tc.FuncCall.Name)
	}
}

func TestSanitizeFixesInvalidRoleAndDemotesOrphanTool(t *testing.T) {
	oldCfg := cfg
	t.Cleanup(func() { cfg = oldCfg })
	cfg = &config.Config{UserRole: "user", AssistantRole: "CodingAssistant", ToolRole: "tool"}

	msgs := []models.RoleMsg{
		{Role: "system", Content: "sys"},
		{Role: "\")`. An `", Content: "\")`. An `:\n"},
		{Role: "tool", Content: "result", ToolCallID: "call_1"},
		{Role: "CodingAssistant", Content: "ok"},
	}
	out := sanitizeToolMessagesForAPI(msgs)
	if out[1].Role != "user" {
		t.Fatalf("invalid role was not fixed: %q", out[1].Role)
	}
	if out[2].Role != "user" || out[2].ToolCallID != "" {
		t.Fatalf("orphan tool result was not demoted: %+v", out[2])
	}
	if out[3].Role != "CodingAssistant" {
		t.Fatalf("valid custom role was changed: %q", out[3].Role)
	}
}

func TestKnownToTagIgnoresProseAtTokens(t *testing.T) {
	oldCfg := cfg
	oldMap := chatMap
	oldActive := activeChatName
	t.Cleanup(func() { cfg, chatMap, activeChatName = oldCfg, oldMap, oldActive })
	cfg = &config.Config{CharSpecificContextEnabled: true, CharSpecificContextTag: "@"}
	chatMap = map[string]*models.Chat{}
	activeChatName = ""

	text := "Token matching: an `@` only starts a token at the start (` `, `\"`), and an open quote (`@\"my fi`) keeps spaces; `mail@example.com` and `see@a.txt` no longer fire."
	if got := parseKnownToTag(text); len(got) != 0 {
		t.Fatalf("prose @ tokens parsed as known_to: %v", got)
	}
	if got := parseKnownToTag("Secret @Alice,Bob@ message"); len(got) != 2 {
		t.Fatalf("valid tag failed: %v", got)
	}
}
