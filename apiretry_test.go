package main

import (
	"bytes"
	"context"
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

func retryIntPtr(v int) *int { return &v }

func TestShouldRetryAPIResponse(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"429 overloaded", 429, "API Error: The inference service is overloaded. Please try again later.", true},
		{"500 server error", 500, "internal error", true},
		{"502 bad gateway", 502, "bad gateway", true},
		{"503 unavailable", 503, "service unavailable", true},
		{"408 timeout", 408, "timeout", true},
		{"409 conflict", 409, "conflict", true},
		{"400 bad request", 400, "invalid request", false},
		{"401 unauthorized", 401, "unauthorized", false},
		{"404 not found", 404, "not found", false},
		{"429 quota exhausted", 429, `{"error":{"message":"insufficient_quota"}}`, false},
		{"429 usage limit", 429, `{"error":{"type":"GoUsageLimitError","message":"Monthly usage limit reached"}}`, false},
		{"429 billing", 429, `{"error":{"message":"Please check your billing settings"}}`, false},
		{"429 zhipu code", 429, `{"error":{"code":1308,"message":"usage limit"}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldRetryAPIResponse(tc.status, tc.body); got != tc.want {
				t.Errorf("shouldRetryAPIResponse(%d, %q) = %v, want %v", tc.status, tc.body, got, tc.want)
			}
		})
	}
}

func TestServerRetryDelayAndCaps(t *testing.T) {
	cfg := &config.Config{
		APIRetryBaseDelayMs: retryIntPtr(100),
		APIRetryMaxDelayMs:  retryIntPtr(1500),
	}

	h := http.Header{}
	h.Set("Retry-After", "2")
	if got := apiRetryDelay(cfg, 1, h); got != 1500*time.Millisecond {
		t.Errorf("Retry-After 2s capped = %v, want 1500ms", got)
	}

	h = http.Header{}
	h.Set("Retry-After-Ms", "250")
	if got := apiRetryDelay(cfg, 1, h); got != 250*time.Millisecond {
		t.Errorf("Retry-After-Ms = %v, want 250ms", got)
	}

	future := time.Now().Add(10 * time.Second).UTC().Format(http.TimeFormat)
	h = http.Header{}
	h.Set("Retry-After", future)
	if got := apiRetryDelay(cfg, 1, h); got != 1500*time.Millisecond {
		t.Errorf("Retry-After date capped = %v, want 1500ms", got)
	}

	h = http.Header{}
	if got := apiRetryDelay(cfg, 2, h); got != 200*time.Millisecond {
		t.Errorf("fallback attempt 2 = %v, want 200ms", got)
	}
}

func TestSleepRetryCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepRetry(ctx, time.Second) {
		t.Fatal("sleepRetry returned true on a cancelled context")
	}
	if !sleepRetry(context.Background(), 0) {
		t.Fatal("sleepRetry returned false for zero delay on a live context")
	}
}

func TestSendMsgToLLMRetriesTransientErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n <= 2 {
			w.Header().Set("Retry-After-Ms", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"message":"The inference service is overloaded. Please try again later."}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"hello"},"finish_reason":null}]}`+"\n\n")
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
		APIMaxRetries:       retryIntPtr(3),
		APIRetryBaseDelayMs: retryIntPtr(1),
		APIRetryMaxDelayMs:  retryIntPtr(50),
	}
	logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	chatBody = &models.ChatBody{
		Model:    "test",
		Stream:   true,
		Messages: []models.RoleMsg{{Role: "user", Content: "hi"}},
	}
	// Drain any leftovers from other tests.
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
	for len(chunkChan) > 0 {
		out.WriteString(<-chunkChan)
	}

	if got := calls.Load(); got != 3 {
		t.Errorf("server calls = %d, want 3 (two retries then success)", got)
	}
	if !strings.Contains(out.String(), "hello") {
		t.Errorf("streamed output = %q, want it to contain hello", out.String())
	}
}
