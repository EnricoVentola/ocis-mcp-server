package toolgate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type noArgs struct{}

// newServer returns a server with three tools of different kinds.
func newServer(t *testing.T) *mcp.Server {
	t.Helper()
	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	add := func(name, desc string, ann *mcp.ToolAnnotations) {
		mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc, Annotations: ann},
			func(context.Context, *mcp.CallToolRequest, noArgs) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ran " + name}}}, nil, nil
			})
	}
	yes := true
	add("ocis_list_files", "List files. More detail here.", &mcp.ToolAnnotations{ReadOnlyHint: true})
	add("ocis_delete_user", "Delete a user.", &mcp.ToolAnnotations{DestructiveHint: &yes})
	add("ocis_create_folder", "Create a folder.", &mcp.ToolAnnotations{})
	return s
}

// connect starts a client session against the server, after the gate middleware is installed.
func connect(t *testing.T, s *mcp.Server) *mcp.ClientSession {
	t.Helper()
	ct, st := mcp.NewInMemoryTransports()
	if _, err := s.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestCatalog(t *testing.T) {
	g, err := New(newServer(t), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.LoadCatalog(context.Background()); err != nil {
		t.Fatal(err)
	}
	cat := g.Catalog()
	if len(cat) != 3 || cat[0].Name != "ocis_create_folder" {
		t.Fatalf("catalog = %+v", cat)
	}
	byName := map[string]ToolInfo{}
	for _, c := range cat {
		byName[c.Name] = c
	}
	if !byName["ocis_list_files"].ReadOnly || byName["ocis_list_files"].Description != "List files." {
		t.Errorf("list_files = %+v", byName["ocis_list_files"])
	}
	if !byName["ocis_delete_user"].Destructive || byName["ocis_create_folder"].Destructive {
		t.Errorf("destructive flags wrong: %+v", byName)
	}
	if g.Persistent() {
		t.Error("gate without dir must not be persistent")
	}
}

func TestDisabledToolsAreHiddenAndRefused(t *testing.T) {
	s := newServer(t)
	g, _ := New(s, "")
	if err := g.LoadCatalog(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.AddReceivingMiddleware(g.Middleware())
	cs := connect(t, s)

	if err := g.Set("ocis_delete_user", false, "admin"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(toolNames(t, cs), ","); strings.Contains(got, "ocis_delete_user") || strings.Contains(got, refreshTool) {
		t.Errorf("tools/list = %s", got)
	}

	// A client with an old tool list still cannot call it.
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "ocis_delete_user", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "disabled by the server administrator") {
		t.Errorf("call to disabled tool = %+v", res)
	}

	// Re-enabled: listed and callable again.
	if err := g.Set("ocis_delete_user", true, "admin"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(toolNames(t, cs), ","); !strings.Contains(got, "ocis_delete_user") {
		t.Errorf("re-enabled tool missing: %s", got)
	}
	res, err = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "ocis_delete_user", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Errorf("call after re-enable = %+v, %v", res, err)
	}

	if err := g.Set("no_such_tool", false, "admin"); err == nil {
		t.Error("want error for unknown tool")
	}
}

func TestClientsAreNotifiedOfChanges(t *testing.T) {
	s := newServer(t)
	g, _ := New(s, "")
	_ = g.LoadCatalog(context.Background())
	s.AddReceivingMiddleware(g.Middleware())

	changed := make(chan struct{}, 4)
	ct, st := mcp.NewInMemoryTransports()
	if _, err := s.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changed <- struct{}{} },
	}).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()

	if err := g.Set("ocis_create_folder", false, "admin"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("client was not notified that the tool list changed")
	}
}

func TestPersistence(t *testing.T) {
	dir := t.TempDir()
	g, err := New(newServer(t), dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = g.LoadCatalog(context.Background())
	if err := g.CheckWritable(); err != nil {
		t.Fatal(err)
	}
	if err := g.Set("ocis_delete_user", false, "Alice Admin"); err != nil {
		t.Fatal(err)
	}

	var st state
	b, err := os.ReadFile(filepath.Join(dir, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Disabled) != 1 || st.Disabled[0] != "ocis_delete_user" || st.UpdatedBy != "Alice Admin" {
		t.Errorf("saved state = %+v", st)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}

	// A restart loads the saved state.
	g2, err := New(newServer(t), dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = g2.LoadCatalog(context.Background())
	if !g2.Disabled("ocis_delete_user") || g2.DisabledCount() != 1 {
		t.Error("disabled tool not restored after restart")
	}
	if at, by := g2.LastChange(); by != "Alice Admin" || at.IsZero() {
		t.Errorf("last change = %v %q", at, by)
	}
}

func TestDamagedStateFileStopsStartup(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, stateFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(newServer(t), dir); err == nil {
		t.Fatal("a damaged settings file must stop startup, not re-enable every tool")
	}
}

func TestFailedSaveDoesNotApply(t *testing.T) {
	dir := t.TempDir()
	g, _ := New(newServer(t), filepath.Join(dir, "missing-subdir"))
	_ = g.LoadCatalog(context.Background())
	if err := g.CheckWritable(); err == nil {
		t.Error("CheckWritable should fail for a missing directory")
	}
	if err := g.Set("ocis_delete_user", false, "admin"); err == nil {
		t.Fatal("want save error")
	}
	if g.Disabled("ocis_delete_user") {
		t.Error("a change that could not be saved must not take effect")
	}
}

func TestUnknownToolsInStateFileAreIgnored(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, stateFile), []byte(`{"disabled":["ocis_renamed_tool","ocis_delete_user"]}`), 0o600)
	g, err := New(newServer(t), dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = g.LoadCatalog(context.Background())
	if g.DisabledCount() != 1 {
		t.Errorf("DisabledCount = %d, want 1 (unknown names not counted)", g.DisabledCount())
	}
}
