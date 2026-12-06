// Package admin implements the optional admin dashboard: an in-memory record of MCP sessions
// (who is connected, with which client, using which tools) and a web UI to view it that only
// oCIS administrators can open.
package admin

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// maxSessions caps the sessions kept in memory; the least recently seen are dropped first.
	maxSessions = 1000
	// maxCalls is the number of recent tool calls kept for the activity feed.
	maxCalls = 200
	// retainFor is how long a session is remembered after its last request.
	retainFor = 24 * time.Hour
	// maxMethods caps the distinct request types counted per session; further types are
	// counted as "other" (method names come from the client).
	maxMethods = 32
	// otherMethod buckets request types beyond maxMethods or with overlong names.
	otherMethod = "other"
)

// Session describes one MCP session as seen by the server. Tool arguments and results are
// never recorded.
type Session struct {
	ID            string
	User          string // preferred username, or the token subject
	Client        string // client name from the MCP initialize request, e.g. "claude-ai"
	ClientVersion string
	Protocol      string // negotiated MCP protocol version
	Started       time.Time
	LastSeen      time.Time
	Requests      int
	ToolCalls     int
	Errors        int
	Tools         map[string]int // tool name -> calls
	Methods       map[string]int // MCP request type (e.g. "tools/list") -> count
}

// MethodCount is an MCP request type with its count.
type MethodCount struct {
	Method string
	Count  int
}

// RequestTypes returns the session's request types, most frequent first.
func (s Session) RequestTypes() []MethodCount { return sortedMethods(s.Methods) }

// Call is one tool call in the activity feed.
type Call struct {
	Time     time.Time
	User     string
	Client   string
	Tool     string
	OK       bool
	Duration time.Duration
}

// UserSummary aggregates one user's sessions.
type UserSummary struct {
	User           string
	Clients        []string
	Sessions       int
	ActiveSessions int
	Requests       int
	ToolCalls      int
	Errors         int
	FirstSeen      time.Time
	LastSeen       time.Time
	TopTools       []ToolCount
}

// ToolCount is a tool name with its number of calls.
type ToolCount struct {
	Tool  string
	Count int
}

// Overview is a consistent snapshot of the tracker for display.
type Overview struct {
	Users    []UserSummary
	Sessions []Session     // most recently seen first
	Calls    []Call        // newest first
	Active   int           // sessions seen within the idle timeout
	Methods  []MethodCount // request types across all sessions, most frequent first
}

// Tracker records MCP sessions in memory. It is safe for concurrent use. Data is lost on restart.
type Tracker struct {
	idle time.Duration
	now  func() time.Time

	mu       sync.Mutex
	sessions map[string]*Session
	calls    []Call // ring buffer of the last maxCalls tool calls
	next     int
}

// NewTracker returns a tracker that treats sessions idle for longer than idle as inactive.
func NewTracker(idle time.Duration) *Tracker {
	return &Tracker{idle: idle, now: time.Now, sessions: make(map[string]*Session)}
}

// Middleware returns MCP server middleware that records every request.
func (t *Tracker) Middleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			start := t.now()
			res, err := next(ctx, method, req)
			t.record(method, req, res, err, t.now().Sub(start))
			return res, err
		}
	}
}

func (t *Tracker) record(method string, req mcp.Request, res mcp.Result, err error, d time.Duration) {
	id := "stdio"
	var ss *mcp.ServerSession
	if s, ok := req.GetSession().(*mcp.ServerSession); ok && s != nil {
		ss = s
		if sid := s.ID(); sid != "" {
			id = sid
		}
	}
	user := callerName(req)
	now := t.now()

	t.mu.Lock()
	defer t.mu.Unlock()

	s, ok := t.sessions[id]
	if !ok {
		t.pruneLocked(now)
		s = &Session{ID: id, Started: now, Tools: map[string]int{}, Methods: map[string]int{}}
		t.sessions[id] = s
	}
	s.LastSeen = now
	s.Requests++
	key := method
	if len(key) > 64 {
		key = otherMethod
	}
	if _, seen := s.Methods[key]; !seen && len(s.Methods) >= maxMethods {
		key = otherMethod
	}
	s.Methods[key]++
	if user != "" {
		s.User = user
	}
	if ss != nil {
		if p := ss.InitializeParams(); p != nil {
			if p.ClientInfo != nil {
				s.Client, s.ClientVersion = p.ClientInfo.Name, p.ClientInfo.Version
			}
			s.Protocol = p.ProtocolVersion
		}
	}

	if method != "tools/call" {
		return
	}
	tool := ""
	if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && p != nil {
		tool = p.Name
	}
	okCall := err == nil
	if r, isTool := res.(*mcp.CallToolResult); isTool && r != nil && r.IsError {
		okCall = false
	}
	s.ToolCalls++
	s.Tools[tool]++
	if !okCall {
		s.Errors++
	}
	c := Call{Time: now, User: s.User, Client: s.Client, Tool: tool, OK: okCall, Duration: d}
	if len(t.calls) < maxCalls {
		t.calls = append(t.calls, c)
	} else {
		t.calls[t.next] = c
	}
	t.next = (t.next + 1) % maxCalls
}

// pruneLocked forgets sessions not seen for retainFor and, if still full, the least
// recently seen session. The caller holds t.mu.
func (t *Tracker) pruneLocked(now time.Time) {
	for id, s := range t.sessions {
		if now.Sub(s.LastSeen) > retainFor {
			delete(t.sessions, id)
		}
	}
	for len(t.sessions) >= maxSessions {
		var oldest *Session
		for _, s := range t.sessions {
			if oldest == nil || s.LastSeen.Before(oldest.LastSeen) {
				oldest = s
			}
		}
		delete(t.sessions, oldest.ID)
	}
}

// IsActive reports whether a session was seen within the idle timeout at time now.
func (t *Tracker) IsActive(s Session, now time.Time) bool {
	return now.Sub(s.LastSeen) <= t.idle
}

// Snapshot returns a copy of the current state, grouped for display.
func (t *Tracker) Snapshot() Overview {
	now := t.now()
	t.mu.Lock()
	sessions := make([]Session, 0, len(t.sessions))
	for _, s := range t.sessions {
		if now.Sub(s.LastSeen) > retainFor {
			continue
		}
		cp := *s
		cp.Tools = make(map[string]int, len(s.Tools))
		for k, v := range s.Tools {
			cp.Tools[k] = v
		}
		cp.Methods = make(map[string]int, len(s.Methods))
		for k, v := range s.Methods {
			cp.Methods[k] = v
		}
		sessions = append(sessions, cp)
	}
	// Copy the ring oldest-first (once full, the oldest entry sits at t.next), then reverse.
	calls := make([]Call, 0, len(t.calls))
	if len(t.calls) == maxCalls {
		calls = append(calls, t.calls[t.next:]...)
		calls = append(calls, t.calls[:t.next]...)
	} else {
		calls = append(calls, t.calls...)
	}
	t.mu.Unlock()
	for i, j := 0, len(calls)-1; i < j; i, j = i+1, j-1 {
		calls[i], calls[j] = calls[j], calls[i]
	}

	sort.Slice(sessions, func(i, j int) bool { return sessions[i].LastSeen.After(sessions[j].LastSeen) })

	byUser := map[string]*UserSummary{}
	tools := map[string]map[string]int{}
	clients := map[string]map[string]bool{}
	active := 0
	methods := map[string]int{}
	for _, s := range sessions {
		for k, v := range s.Methods {
			methods[k] += v
		}
		name := s.User
		if name == "" {
			name = "(unknown)"
		}
		u, ok := byUser[name]
		if !ok {
			u = &UserSummary{User: name, FirstSeen: s.Started, LastSeen: s.LastSeen}
			byUser[name] = u
			tools[name] = map[string]int{}
			clients[name] = map[string]bool{}
		}
		u.Sessions++
		u.Requests += s.Requests
		if t.IsActive(s, now) {
			u.ActiveSessions++
			active++
		}
		u.ToolCalls += s.ToolCalls
		u.Errors += s.Errors
		if s.Started.Before(u.FirstSeen) {
			u.FirstSeen = s.Started
		}
		if s.LastSeen.After(u.LastSeen) {
			u.LastSeen = s.LastSeen
		}
		for k, v := range s.Tools {
			tools[name][k] += v
		}
		if s.Client != "" {
			clients[name][strings.TrimSpace(s.Client+" "+s.ClientVersion)] = true
		}
	}

	users := make([]UserSummary, 0, len(byUser))
	for name, u := range byUser {
		for c := range clients[name] {
			u.Clients = append(u.Clients, c)
		}
		sort.Strings(u.Clients)
		u.TopTools = topTools(tools[name], 3)
		users = append(users, *u)
	}
	sort.Slice(users, func(i, j int) bool { return users[i].LastSeen.After(users[j].LastSeen) })

	return Overview{Users: users, Sessions: sessions, Calls: calls, Active: active, Methods: sortedMethods(methods)}
}

func sortedMethods(m map[string]int) []MethodCount {
	out := make([]MethodCount, 0, len(m))
	for k, v := range m {
		out = append(out, MethodCount{Method: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Method < out[j].Method
	})
	return out
}

// methodDescriptions explains common MCP request types in plain words for the dashboard.
var methodDescriptions = map[string]string{
	"initialize":                       "Connection setup: the app introduces itself",
	"notifications/initialized":        "Connection ready",
	"ping":                             "Keep-alive check",
	"tools/list":                       "App asked which tools exist",
	"tools/call":                       "Claude used a tool",
	"prompts/list":                     "App asked which guided prompts exist",
	"prompts/get":                      "A guided prompt was opened",
	"resources/list":                   "App asked which resources exist",
	"resources/templates/list":         "App asked which resource templates exist",
	"resources/read":                   "A resource (ocis://...) was read",
	"resources/subscribe":              "App subscribed to resource updates",
	"resources/unsubscribe":            "App unsubscribed from resource updates",
	"completion/complete":              "Argument autocompletion",
	"logging/setLevel":                 "App changed the server's log level for it",
	"notifications/cancelled":          "App cancelled a request in progress",
	"notifications/roots/list_changed": "App's roots changed",
	otherMethod:                        "Other or unrecognised request types",
}

// Describe returns a plain-language explanation of an MCP request type, or "".
func Describe(method string) string { return methodDescriptions[method] }

func topTools(m map[string]int, n int) []ToolCount {
	out := make([]ToolCount, 0, len(m))
	for k, v := range m {
		out = append(out, ToolCount{Tool: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Tool < out[j].Tool
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// callerName identifies the user behind a request without exposing credentials.
func callerName(req mcp.Request) string {
	extra := req.GetExtra()
	if extra == nil || extra.TokenInfo == nil {
		return ""
	}
	if name, ok := extra.TokenInfo.Extra["username"].(string); ok && name != "" {
		return name
	}
	return extra.TokenInfo.UserID
}
