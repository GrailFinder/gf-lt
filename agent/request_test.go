package agent

import (
	"bytes"
	"compress/gzip"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gf-lt/config"
)

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestDecodeResponseBodyGzip(t *testing.T) {
	plain := []byte(`{"hello":"world"}`)
	compressed := gzipBytes(t, plain)

	if got := decodeResponseBody(compressed, ""); !bytes.Equal(got, plain) {
		t.Errorf("gzip magic without header decoded to %q, want %q", got, plain)
	}
	if got := decodeResponseBody(compressed, "gzip"); !bytes.Equal(got, plain) {
		t.Errorf("gzip with Content-Encoding decoded to %q, want %q", got, plain)
	}
	if got := decodeResponseBody(plain, ""); !bytes.Equal(got, plain) {
		t.Errorf("plain body changed to %q", got)
	}
}

func TestLLMRequestDecompressesGzipResponse(t *testing.T) {
	payload := []byte(`{"choices":[{"message":{"content":"summary text"}}]}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") == "" {
			t.Error("request did not advertise Accept-Encoding")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(gzipBytes(t, payload))
	}))
	defer srv.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := NewAgentClient(&config.Config{CurrentAPI: srv.URL, CurrentModel: "test-model"}, log, func() string {
		return "test-token"
	})
	got, err := client.LLMRequest(strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("LLMRequest: %v", err)
	}
	if string(got) != "summary text" {
		t.Fatalf("LLMRequest returned %q, want %q", got, "summary text")
	}
}
