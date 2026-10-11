package mcp

import (
	"context"
	"os"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Live check against a locally running stateless MCP server. Skipped unless
// MCP_LIVE_URL is set, e.g.
//	MCP_LIVE_URL=http://127.0.0.1:8099/mcp go test ./mcp/ -run TestLiveStateless -v
func TestLiveStateless(t *testing.T) {
	url := liveURL()
	if url == "" {
		t.Skip("set MCP_LIVE_URL to run")
	}
	ctx := context.Background()

	transport := &sdk.StreamableClientTransport{Endpoint: url, DisableStandaloneSSE: true}
	client := sdk.NewClient(&sdk.Implementation{Name: ClientName, Version: ClientVersion}, nil)

	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	t.Logf("negotiated protocol version: %s, session id: %q", session.InitializeResult().ProtocolVersion, session.ID())

	tools, err := session.ListTools(ctx, &sdk.ListToolsParams{})
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	t.Logf("tools (%d): %s", len(tools.Tools), toolNames(tools.Tools))

	// Call a no-argument tool if the server has one; not every server has "ping".
	var call string
	for _, cand := range []string{"ping", "krita_health", "server_info"} {
		for _, tl := range tools.Tools {
			if tl.Name == cand {
				call = cand
			}
		}
	}
	if call == "" {
		t.Log("no no-argument tool to probe, discovery only")
		return
	}

	res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: call, Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("call %s: %v", call, err)
	}
	if res.IsError {
		t.Fatalf("%s returned error: %s", call, toolText(res.Content))
	}
	t.Logf("%s -> %s", call, toolText(res.Content))
}

func toolNames(tools []*sdk.Tool) string {
	names := make([]string, len(tools))
	for i, tl := range tools {
		names[i] = tl.Name
	}
	return strings.Join(names, ", ")
}

func toolText(content []sdk.Content) string {
	var b strings.Builder
	for _, c := range content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func liveURL() string {
	return strings.TrimSpace(os.Getenv("MCP_LIVE_URL"))
}
