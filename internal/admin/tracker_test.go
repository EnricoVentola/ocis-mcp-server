package admin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func toolReq(user, tool string) *mcp.CallToolRequest {
	return &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{Name: tool, Arguments: []byte(`{"path":"/private"}`)},
		Extra:  &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{UserID: "sub-" + user, Extra: map[string]any{"username": user}}},
	}
}

func TestTrackerRecordsCallsAndGroupsByUser(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)}
	tr := NewTracker(time.Hour)
	tr.now = c.now

	ok := tr.Middleware()(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		return &mcp.CallToolResult{}, nil
	})
	toolErr := tr.Middleware()(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		return &mcp.CallToolResult{IsError: true}, nil
	})
	protoErr := tr.Middleware()(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		return nil, errors.New("boom")
	})

	_, _ = ok(context.Background(), "tools/call", toolReq("alice", "ocis_list_files"))
	c.t = c.t.Add(time.Minute)
	_, _ = ok(context.Background(), "tools/call", toolReq("alice", "ocis_list_files"))
	_, _ = toolErr(context.Background(), "tools/call", toolReq("alice", "ocis_delete_user"))
	_, _ = protoErr(context.Background(), "tools/call", toolReq("alice", "ocis_search"))
	_, _ = ok(context.Background(), "tools/list", toolReq("alice", ""))

	ov := tr.Snapshot()
	// Requests without a session object all count as one "stdio" session.
	if len(ov.Sessions) != 1 || ov.Sessions[0].ID != "stdio" {
		t.Fatalf("sessions = %+v", ov.Sessions)
	}
	s := ov.Sessions[0]
	if s.Requests != 5 || s.ToolCalls != 4 || s.Errors != 2 || s.User != "alice" {
		t.Errorf("session = %+v", s)
	}
	if len(ov.Users) != 1 {
		t.Fatalf("users = %+v", ov.Users)
	}
	u := ov.Users[0]
	if u.User != "alice" || u.ToolCalls != 4 || u.Errors != 2 || u.ActiveSessions != 1 {
		t.Errorf("user = %+v", u)
	}
	if len(u.TopTools) == 0 || u.TopTools[0] != (ToolCount{"ocis_list_files", 2}) {
		t.Errorf("top tools = %+v", u.TopTools)
	}
	if len(ov.Calls) != 4 || ov.Calls[0].Tool != "ocis_search" || ov.Calls[0].OK {
		t.Errorf("calls should be newest first with outcome: %+v", ov.Calls)
	}
	if ov.Active != 1 {
		t.Errorf("active = %d", ov.Active)
	}

	// Idle beyond the timeout: inactive but still listed; beyond retention: forgotten.
	c.t = c.t.Add(2 * time.Hour)
	if ov := tr.Snapshot(); ov.Active != 0 || len(ov.Sessions) != 1 {
		t.Errorf("after idle: active=%d sessions=%d", ov.Active, len(ov.Sessions))
	}
	c.t = c.t.Add(retainFor)
	if ov := tr.Snapshot(); len(ov.Sessions) != 0 || len(ov.Users) != 0 {
		t.Errorf("after retention: %+v", ov)
	}
}

func TestTrackerCallRingKeepsNewest(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)}
	tr := NewTracker(time.Hour)
	tr.now = c.now
	h := tr.Middleware()(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		return &mcp.CallToolResult{}, nil
	})
	for i := range maxCalls + 25 {
		c.t = c.t.Add(time.Second)
		_, _ = h(context.Background(), "tools/call", toolReq("bob", "tool"+string(rune('a'+i%26))))
	}
	calls := tr.Snapshot().Calls
	if len(calls) != maxCalls {
		t.Fatalf("len = %d, want %d", len(calls), maxCalls)
	}
	for i := 1; i < len(calls); i++ {
		if !calls[i-1].Time.After(calls[i].Time) {
			t.Fatalf("calls not strictly newest first at %d: %v then %v", i, calls[i-1].Time, calls[i].Time)
		}
	}
	if !calls[0].Time.Equal(c.t) {
		t.Errorf("newest call = %v, want %v", calls[0].Time, c.t)
	}
}

func TestTrackerCapsSessions(t *testing.T) {
	tr := NewTracker(time.Hour)
	base := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	tr.mu.Lock()
	for i := range maxSessions {
		id := string(rune(i + 1000))
		tr.sessions[id] = &Session{ID: id, LastSeen: base.Add(time.Duration(i) * time.Second), Tools: map[string]int{}}
	}
	oldest := string(rune(1000))
	tr.pruneLocked(base.Add(time.Hour))
	_, stillThere := tr.sessions[oldest]
	n := len(tr.sessions)
	tr.mu.Unlock()
	if stillThere || n != maxSessions-1 {
		t.Errorf("want oldest evicted and %d left, got stillThere=%v n=%d", maxSessions-1, stillThere, n)
	}
}

var okHandler = func(context.Context, string, mcp.Request) (mcp.Result, error) {
	return &mcp.CallToolResult{}, nil
}

func TestTrackerCountsRequestTypes(t *testing.T) {
	tr := NewTracker(time.Hour)
	h := tr.Middleware()(okHandler)
	for _, m := range []string{"initialize", "notifications/initialized", "tools/list", "ping", "ping", "tools/call"} {
		_, _ = h(context.Background(), m, toolReq("dave", "ocis_get_me"))
	}
	ov := tr.Snapshot()
	s := ov.Sessions[0]
	if s.Requests != 6 || s.Methods["ping"] != 2 || s.Methods["tools/call"] != 1 || s.Methods["initialize"] != 1 {
		t.Errorf("methods = %v (requests %d)", s.Methods, s.Requests)
	}
	types := s.RequestTypes()
	if len(types) != 5 || types[0] != (MethodCount{"ping", 2}) {
		t.Errorf("RequestTypes should be sorted by count: %+v", types)
	}
	if len(ov.Methods) != 5 || ov.Methods[0].Method != "ping" {
		t.Errorf("overview methods = %+v", ov.Methods)
	}
	if ov.Users[0].Requests != 6 {
		t.Errorf("user requests = %d", ov.Users[0].Requests)
	}
	if Describe("tools/call") == "" || Describe("made/up") != "" {
		t.Error("Describe: want text for known types and none for unknown")
	}
}

func TestTrackerCapsRequestTypes(t *testing.T) {
	tr := NewTracker(time.Hour)
	h := tr.Middleware()(okHandler)
	for i := range maxMethods + 10 {
		_, _ = h(context.Background(), "x/"+string(rune('A'+i)), toolReq("eve", ""))
	}
	_, _ = h(context.Background(), strings.Repeat("y", 100), toolReq("eve", ""))
	m := tr.Snapshot().Sessions[0].Methods
	if len(m) > maxMethods+1 || m[otherMethod] != 11 {
		t.Errorf("want at most %d types with the excess (11) in %q, got %d types, other=%d", maxMethods+1, otherMethod, len(m), m[otherMethod])
	}
}
