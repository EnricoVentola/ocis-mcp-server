// Package toolgate lets an administrator switch individual MCP tools off for everyone.
//
// Disabled tools are removed from every tools/list response and calls to them are refused, so
// a client holding an old tool list cannot use them either. The disabled set can be saved to a
// JSON file (on a volume) so it survives restarts.
package toolgate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// stateFile is the file name inside the state directory.
const stateFile = "tools.json"

// refreshTool is a placeholder briefly added and removed to make the SDK send connected
// clients a notifications/tools/list_changed message; the SDK has no direct way to send one.
const refreshTool = "ocis_mcp_internal_tool_list_refresh"

// ToolInfo describes one tool for display.
type ToolInfo struct {
	Name        string
	Description string
	ReadOnly    bool // annotated as not modifying anything
	Destructive bool // annotated as possibly deleting or overwriting data
}

// state is the persisted form.
type state struct {
	Disabled  []string  `json:"disabled"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

// Gate holds the set of disabled tools. It is safe for concurrent use.
type Gate struct {
	path   string // state file; "" keeps changes in memory only
	server *mcp.Server

	mu        sync.RWMutex
	disabled  map[string]bool
	catalog   []ToolInfo
	known     map[string]bool
	updatedAt time.Time
	updatedBy string
}

// New returns a gate for server. If dir is non-empty, the disabled set is loaded from and
// saved to dir/tools.json. A missing file means every tool is enabled; a file that exists but
// cannot be read is an error, so a damaged file never silently re-enables tools.
func New(server *mcp.Server, dir string) (*Gate, error) {
	g := &Gate{server: server, disabled: map[string]bool{}, known: map[string]bool{}}
	if dir == "" {
		return g, nil
	}
	g.path = filepath.Join(dir, stateFile)
	b, err := os.ReadFile(g.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return g, nil
	case err != nil:
		return nil, fmt.Errorf("reading %s: %w", g.path, err)
	}
	var st state
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", g.path, err)
	}
	for _, name := range st.Disabled {
		g.disabled[name] = true
	}
	g.updatedAt, g.updatedBy = st.UpdatedAt, st.UpdatedBy
	return g, nil
}

// LoadCatalog lists every registered tool through an in-memory client session. Call it after
// the tools are registered and before the gate (or other) middleware is installed, so the
// listing is neither filtered nor recorded.
func (g *Gate) LoadCatalog(ctx context.Context) error {
	clientT, serverT := mcp.NewInMemoryTransports()
	ss, err := g.server.Connect(ctx, serverT, nil)
	if err != nil {
		return err
	}
	defer func() { _ = ss.Close() }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "toolgate-catalog", Version: "1"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		return err
	}
	defer func() { _ = cs.Close() }()

	var tools []ToolInfo
	for t, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		info := ToolInfo{Name: t.Name, Description: firstSentence(t.Description)}
		if a := t.Annotations; a != nil {
			info.ReadOnly = a.ReadOnlyHint
			info.Destructive = a.DestructiveHint != nil && *a.DestructiveHint && !a.ReadOnlyHint
		}
		tools = append(tools, info)
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })

	g.mu.Lock()
	defer g.mu.Unlock()
	g.catalog = tools
	for _, t := range tools {
		g.known[t.Name] = true
	}
	var unknown []string
	for name := range g.disabled {
		if !g.known[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		slog.Warn("disabled tools in the state file do not exist and are ignored", "tools", strings.Join(unknown, ","))
	}
	if n := g.countDisabledLocked(); n > 0 {
		slog.Info("tools disabled by an administrator", "count", n)
	}
	return nil
}

// Persistent reports whether changes are saved to disk.
func (g *Gate) Persistent() bool { return g.path != "" }

// Catalog returns every registered tool, sorted by name.
func (g *Gate) Catalog() []ToolInfo {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return append([]ToolInfo(nil), g.catalog...)
}

// Disabled reports whether a tool is switched off.
func (g *Gate) Disabled(name string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.disabled[name]
}

// LastChange returns when and by whom the disabled set was last changed.
func (g *Gate) LastChange() (time.Time, string) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.updatedAt, g.updatedBy
}

// DisabledCount returns how many existing tools are switched off.
func (g *Gate) DisabledCount() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.countDisabledLocked()
}

func (g *Gate) countDisabledLocked() int {
	n := 0
	for name := range g.disabled {
		if g.known[name] {
			n++
		}
	}
	return n
}

// Set switches a tool on or off, saves the change (if persistent) and tells connected clients
// that the tool list changed. If saving fails, the change is not applied.
func (g *Gate) Set(name string, enabled bool, by string) error {
	g.mu.Lock()
	if !g.known[name] {
		g.mu.Unlock()
		return fmt.Errorf("unknown tool %q", name)
	}
	if g.disabled[name] == !enabled {
		g.mu.Unlock()
		return nil // already in the requested state
	}
	next := make(map[string]bool, len(g.disabled)+1)
	for k, v := range g.disabled {
		next[k] = v
	}
	if enabled {
		delete(next, name)
	} else {
		next[name] = true
	}
	now := time.Now().UTC()
	if err := g.save(next, now, by); err != nil {
		g.mu.Unlock()
		return err
	}
	g.disabled, g.updatedAt, g.updatedBy = next, now, by
	g.mu.Unlock()

	slog.Info("tool availability changed by administrator", "tool", name, "enabled", enabled, "by", by)
	g.notify()
	return nil
}

// save writes the state atomically (temporary file, then rename). The caller holds g.mu.
func (g *Gate) save(disabled map[string]bool, at time.Time, by string) error {
	if g.path == "" {
		return nil
	}
	st := state{UpdatedAt: at, UpdatedBy: by, Disabled: []string{}}
	for name := range disabled {
		st.Disabled = append(st.Disabled, name)
	}
	sort.Strings(st.Disabled)
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(g.path), stateFile+".*.tmp")
	if err != nil {
		return fmt.Errorf("saving tool settings: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("saving tool settings: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("saving tool settings: %w", err)
	}
	if err := os.Rename(tmp.Name(), g.path); err != nil {
		return fmt.Errorf("saving tool settings: %w", err)
	}
	return nil
}

// notify makes the SDK send notifications/tools/list_changed to connected clients. Adding and
// removing a placeholder within the SDK's batching window produces a single notification; the
// placeholder is also filtered from listings in case a client lists tools in between.
func (g *Gate) notify() {
	if g.server == nil {
		return
	}
	g.server.AddTool(&mcp.Tool{Name: refreshTool, InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "not available"}}}, nil
		})
	g.server.RemoveTools(refreshTool)
}

// CheckWritable verifies that the state directory accepts writes, so a misconfigured volume
// is reported at startup rather than on the first toggle.
func (g *Gate) CheckWritable() error {
	if g.path == "" {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(g.path), stateFile+".*.probe")
	if err != nil {
		return err
	}
	_ = f.Close()
	return os.Remove(f.Name())
}

// Middleware hides disabled tools from tools/list and refuses calls to them.
func (g *Gate) Middleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && p != nil && (p.Name == refreshTool || g.Disabled(p.Name)) {
					return &mcp.CallToolResult{
						IsError: true,
						Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(
							"The tool %q has been disabled by the server administrator.", p.Name)}},
					}, nil
				}
			}
			res, err := next(ctx, method, req)
			if method != "tools/list" || err != nil {
				return res, err
			}
			r, ok := res.(*mcp.ListToolsResult)
			if !ok || r == nil {
				return res, err
			}
			filtered := make([]*mcp.Tool, 0, len(r.Tools))
			for _, t := range r.Tools {
				if t.Name != refreshTool && !g.Disabled(t.Name) {
					filtered = append(filtered, t)
				}
			}
			out := *r
			out.Tools = filtered
			return &out, nil
		}
	}
}

func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, ". "); i > 0 {
		return s[:i+1]
	}
	return s
}
