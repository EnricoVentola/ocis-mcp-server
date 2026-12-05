package middleware

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestLogRequestsToolCall(t *testing.T) {
	logs := captureLogs(t)
	h := LogRequests("fallback")(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		return &mcp.CallToolResult{}, nil
	})
	req := &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{Name: "ocis_list_files", Arguments: []byte(`{"path":"/secret-plans"}`)},
		Extra:  &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{UserID: "sub-1", Extra: map[string]any{"username": "alice", "access_token": "tok-SECRET"}}},
	}
	if _, err := h(context.Background(), "tools/call", req); err != nil {
		t.Fatal(err)
	}
	out := logs.String()
	for _, want := range []string{"level=INFO", "tool=ocis_list_files", "user=alice", "duration_ms="} {
		if !strings.Contains(out, want) {
			t.Errorf("log missing %q: %s", want, out)
		}
	}
	for _, leak := range []string{"tok-SECRET", "secret-plans"} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaked %q: %s", leak, out)
		}
	}
}

func TestLogRequestsErrorsAndFallbackUser(t *testing.T) {
	logs := captureLogs(t)
	h := LogRequests("claude-bot")(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "HTTP 404: not found"}}}, nil
	})
	if _, err := h(context.Background(), "tools/call", &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "ocis_get_file_info"}}); err != nil {
		t.Fatal(err)
	}
	out := logs.String()
	for _, want := range []string{"level=WARN", "user=claude-bot", `error="HTTP 404: not found"`} {
		if !strings.Contains(out, want) {
			t.Errorf("log missing %q: %s", want, out)
		}
	}

	logs.Reset()
	h = LogRequests("")(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		return nil, errors.New("boom")
	})
	_, _ = h(context.Background(), "tools/list", &mcp.ListToolsRequest{})
	if !strings.Contains(logs.String(), "MCP request failed") || !strings.Contains(logs.String(), "error=boom") {
		t.Errorf("want failure logged: %s", logs.String())
	}
}

func TestLogRequestsNonToolMethodsAtDebug(t *testing.T) {
	logs := captureLogs(t)
	h := LogRequests("")(func(context.Context, string, mcp.Request) (mcp.Result, error) { return nil, nil })
	_, _ = h(context.Background(), "tools/list", &mcp.ListToolsRequest{})
	if !strings.Contains(logs.String(), "level=DEBUG") || !strings.Contains(logs.String(), "method=tools/list") {
		t.Errorf("want debug log for tools/list: %s", logs.String())
	}
}
