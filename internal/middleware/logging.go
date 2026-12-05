package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxLoggedError caps how much of a tool's error message is logged.
const maxLoggedError = 300

// LogRequests returns MCP server middleware that logs every request. Tool calls are logged at
// info level with the tool name, the calling user, the duration and the outcome; other MCP
// methods (initialize, tools/list, ...) at debug level. Arguments and results are never
// logged, since they can contain file contents.
//
// defaultUser names the caller when a request carries no per-user token (for example the
// app-token user); in OAuth mode the signed-in user is taken from the verified token.
func LogRequests(defaultUser string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			start := time.Now()
			res, err := next(ctx, method, req)

			attrs := []any{"method", method, "user", callerName(req, defaultUser), "duration_ms", time.Since(start).Milliseconds()}
			if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && p != nil {
				attrs = append(attrs, "tool", p.Name)
			}
			level := slog.LevelDebug
			if method == "tools/call" {
				level = slog.LevelInfo
			}
			switch {
			case err != nil:
				slog.Log(ctx, slog.LevelWarn, "MCP request failed", append(attrs, "error", truncate(err.Error()))...)
			case toolError(res) != "":
				slog.Log(ctx, slog.LevelWarn, "MCP tool returned an error", append(attrs, "error", toolError(res))...)
			default:
				slog.Log(ctx, level, "MCP request", attrs...)
			}
			return res, err
		}
	}
}

// callerName identifies the user behind a request without exposing credentials.
func callerName(req mcp.Request, defaultUser string) string {
	if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
		if name, ok := extra.TokenInfo.Extra["username"].(string); ok && name != "" {
			return name
		}
		if extra.TokenInfo.UserID != "" {
			return extra.TokenInfo.UserID
		}
	}
	return defaultUser
}

// toolError returns the error text of a failed tool call, or "".
func toolError(res mcp.Result) string {
	r, ok := res.(*mcp.CallToolResult)
	if !ok || r == nil || !r.IsError {
		return ""
	}
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok && t.Text != "" {
			return truncate(t.Text)
		}
	}
	return "tool error"
}

func truncate(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > maxLoggedError {
		return s[:maxLoggedError] + "…"
	}
	return s
}

// ClientIP returns the caller's address for logging: the first X-Forwarded-For hop when a
// reverse proxy set one (informational only, not used for access decisions), else RemoteAddr.
func ClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.SplitN(xff, ",", 2)[0])
	}
	return r.RemoteAddr
}
