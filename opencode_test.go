package main

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	"gf-lt/models"
)

func TestIsOpenCodeGoAPI(t *testing.T) {
	savedCfg := *cfg
	defer func() { *cfg = savedCfg }()
	cfg.OpenCodeGoChatAPI = "https://opencode.ai/inference/go/openai/v1/chat/completions"

	cases := []struct {
		api  string
		want bool
	}{
		{"https://opencode.ai/inference/go/openai/v1/chat/completions", true},
		{"https://opencode.ai/zen/go/v1/chat/completions", true},
		{"https://opencode.ai/inference/go/anthropic/v1/messages", true},
		{"https://openrouter.ai/api/v1/chat/completions", false},
		{"https://api.deepseek.com/chat/completions", false},
		{"http://localhost:8080/v1/chat/completions", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isOpenCodeGoAPI(tc.api); got != tc.want {
			t.Errorf("isOpenCodeGoAPI(%q) = %v, want %v", tc.api, got, tc.want)
		}
	}

	// Custom endpoints configured via OpenCodeGoChatAPI must be recognised too.
	cfg.OpenCodeGoChatAPI = "https://proxy.example/v1/chat/completions"
	if !isOpenCodeGoAPI(cfg.OpenCodeGoChatAPI) {
		t.Error("custom OpenCodeGoChatAPI was not recognised")
	}
}

func TestOpenCodeGoSessionID(t *testing.T) {
	savedCfg := *cfg
	savedChat := activeChatName
	defer func() {
		*cfg = savedCfg
		activeChatName = savedChat
	}()

	cfg.OpenCodeGoSession = ""
	activeChatName = "chat-a"
	first := openCodeGoSessionID()
	if first == "" {
		t.Fatal("session id is empty")
	}
	if again := openCodeGoSessionID(); again != first {
		t.Errorf("session id not stable: %q != %q", again, first)
	}

	activeChatName = "chat-b"
	if other := openCodeGoSessionID(); other == first {
		t.Errorf("session id did not change with chat: %q", other)
	}

	cfg.OpenCodeGoSession = "fixed-session"
	if got := openCodeGoSessionID(); got != "fixed-session" {
		t.Errorf("configured session not used: %q", got)
	}
}

func TestOpenCodeGoChatGetHeaders(t *testing.T) {
	savedCfg := *cfg
	defer func() { *cfg = savedCfg }()
	cfg.OpenCodeGoSession = "sess-1"

	headers := OpenCodeGoChat{}.GetHeaders()
	if headers["x-opencode-session"] != "sess-1" {
		t.Errorf("x-opencode-session = %q, want sess-1", headers["x-opencode-session"])
	}
	if headers["User-Agent"] == "" {
		t.Error("User-Agent is empty")
	}
}

func TestOpenCodeGoChatParseChunk(t *testing.T) {
	chunk := []byte(`{"choices":[{"index":0,"delta":{"content":"hi","reasoning_content":"why"},"finish_reason":""}]}`)
	got, err := OpenCodeGoChat{}.ParseChunk(chunk)
	if err != nil {
		t.Fatalf("ParseChunk error: %v", err)
	}
	if got.Chunk != "hi" {
		t.Errorf("chunk = %q, want hi", got.Chunk)
	}
	if got.Reasoning != "why" {
		t.Errorf("reasoning = %q, want why", got.Reasoning)
	}
	if got.Finished {
		t.Error("chunk marked finished too early")
	}

	finish := []byte(`{"choices":[{"index":0,"delta":{"content":""},"finish_reason":"stop"}]}`)
	got, err = OpenCodeGoChat{}.ParseChunk(finish)
	if err != nil {
		t.Fatalf("ParseChunk(finish) error: %v", err)
	}
	if !got.Finished {
		t.Error("finish_reason=stop did not mark the chunk finished")
	}
}

func TestOpenCodeGoChatParseToolCall(t *testing.T) {
	chunk := []byte(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"file_read","arguments":"{\"path\":\"a\"}"}}]},"finish_reason":""}]}`)
	got, err := OpenCodeGoChat{}.ParseChunk(chunk)
	if err != nil {
		t.Fatalf("ParseChunk error: %v", err)
	}
	if !got.ToolResp {
		t.Error("tool call chunk not flagged as ToolResp")
	}
	if len(got.ToolCalls) != 1 || got.ToolCalls[0].Function.Name != "file_read" {
		t.Errorf("unexpected tool calls: %+v", got.ToolCalls)
	}
}

func TestOpenCodeGoChatFormMsg(t *testing.T) {
	savedCfg := *cfg
	savedBody := chatBody
	defer func() {
		*cfg = savedCfg
		chatBody = savedBody
	}()

	cfg.UserRole = "user"
	cfg.AssistantRole = "assistant"
	cfg.ToolRole = "tool"
	cfg.ToolUse = false
	cfg.CharSpecificContextEnabled = false
	cfg.DisableRoll = true
	cfg.CurrentAPI = "https://opencode.ai/inference/go/openai/v1/chat/completions"
	chatBody = &models.ChatBody{Model: "glm-5.3-flash", Stream: true}

	r, err := OpenCodeGoChat{}.FormMsg("hello", cfg.UserRole, false)
	if err != nil {
		t.Fatalf("FormMsg error: %v", err)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	var req struct {
		Model    string           `json:"model"`
		Stream   bool             `json:"stream"`
		Messages []models.RoleMsg `json:"messages"`
	}
	if err := json.Unmarshal(data, &req); err != nil {
		t.Fatalf("request is not valid JSON: %v\n%s", err, data)
	}
	if req.Model != "glm-5.3-flash" {
		t.Errorf("model = %q, want glm-5.3-flash", req.Model)
	}
	if !req.Stream {
		t.Error("stream = false, want true")
	}
	if len(req.Messages) == 0 {
		t.Fatal("no messages in request")
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != "user" || !strings.Contains(last.GetText(), "hello") {
		t.Errorf("unexpected last message: %+v", last)
	}
}

func TestOpenCodeGoChatDeepSeekFields(t *testing.T) {
	savedCfg := *cfg
	savedBody := chatBody
	defer func() {
		*cfg = savedCfg
		chatBody = savedBody
	}()

	cfg.UserRole = "user"
	cfg.AssistantRole = "assistant"
	cfg.ToolRole = "tool"
	cfg.ToolUse = false
	cfg.CharSpecificContextEnabled = false
	cfg.DisableRoll = true
	cfg.ReasoningEffort = "medium"
	cfg.CurrentAPI = "https://opencode.ai/inference/go/openai/v1/chat/completions"

	newBody := func() *models.ChatBody {
		return &models.ChatBody{
			Model:  "deepseek-v4.1-flash",
			Stream: true,
			Messages: []models.RoleMsg{
				{Role: "system", Content: "sys"},
				{Role: "assistant", Content: "<think>old thought</think>\nanswer", Stats: &models.ResponseStats{Tokens: 5}},
				{Role: "user", Content: "prior"},
			},
		}
	}
	parseRequest := func(stripThinking bool) (struct {
		Thinking        *models.ThinkingConfig
		ReasoningEffort string
		Messages        []map[string]any
	}, error) {
		cfg.StripThinkingFromAPI = stripThinking
		chatBody = newBody()
		r, err := OpenCodeGoChat{}.FormMsg("hello", cfg.UserRole, false)
		if err != nil {
			return struct {
				Thinking        *models.ThinkingConfig
				ReasoningEffort string
				Messages        []map[string]any
			}{}, err
		}
		data, err := io.ReadAll(r)
		if err != nil {
			return struct {
				Thinking        *models.ThinkingConfig
				ReasoningEffort string
				Messages        []map[string]any
			}{}, err
		}
		var req struct {
			Thinking        *models.ThinkingConfig `json:"thinking"`
			ReasoningEffort string                 `json:"reasoning_effort"`
			Messages        []map[string]any       `json:"messages"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			return struct {
				Thinking        *models.ThinkingConfig
				ReasoningEffort string
				Messages        []map[string]any
			}{}, err
		}
		return struct {
			Thinking        *models.ThinkingConfig
			ReasoningEffort string
			Messages        []map[string]any
		}{req.Thinking, req.ReasoningEffort, req.Messages}, nil
	}

	req, err := parseRequest(true)
	if err != nil {
		t.Fatalf("FormMsg: %v", err)
	}
	if req.Thinking == nil || req.Thinking.Type != "enabled" {
		t.Errorf("thinking = %+v, want enabled", req.Thinking)
	}
	if req.ReasoningEffort != "high" {
		t.Errorf("reasoning_effort = %q, want high (medium clamped like pi)", req.ReasoningEffort)
	}
	foundAssistant := false
	for _, m := range req.Messages {
		if m["role"] != "assistant" {
			continue
		}
		foundAssistant = true
		if _, ok := m["stats"]; ok {
			t.Errorf("assistant message still has stats: %v", m)
		}
		rc, ok := m["reasoning_content"]
		if !ok {
			t.Errorf("assistant message missing reasoning_content: %v", m)
		} else if rc != "" {
			t.Errorf("reasoning_content = %q, want empty with StripThinkingFromAPI=true", rc)
		}
		if content, _ := m["content"].(string); strings.Contains(content, "<think>") {
			t.Errorf("content still has think tags: %q", content)
		}
	}
	if !foundAssistant {
		t.Fatal("no assistant message in request")
	}

	req, err = parseRequest(false)
	if err != nil {
		t.Fatalf("FormMsg (keep thinking): %v", err)
	}
	for _, m := range req.Messages {
		if m["role"] != "assistant" {
			continue
		}
		if got := m["reasoning_content"]; got != "old thought" {
			t.Errorf("reasoning_content = %v, want old thought", got)
		}
		if got := m["content"]; got != "answer" {
			t.Errorf("content = %v, want answer", got)
		}
	}
}
