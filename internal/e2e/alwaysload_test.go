package e2e

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/j75689/cueflow/internal/store"
)

// alwaysLoaded maps each tool to whether it asks Claude Code to load it up front (false: no _meta key).
func alwaysLoaded(t *testing.T, tools []*mcp.Tool) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, tl := range tools {
		v, has := tl.Meta["anthropic/alwaysLoad"]
		if has && v != true {
			t.Fatalf("%s: alwaysLoad is %v", tl.Name, v)
		}
		out[tl.Name] = has
	}
	return out
}

// A run's tool server marks CueFlow's own tools to load up front; a connected MCP server's tools
// carry no such key and stay deferred.
func TestRunToolsAlwaysLoad(t *testing.T) {
	e, team := crewSetup(t)
	ctx := context.Background()
	var created atomic.Int32
	ts := notesServer(t, &created)
	var conn store.Connector
	if code := e.do("POST", "/connectors", map[string]any{"name": "Notes", "type": "mcp_server",
		"config": map[string]any{"endpoint_url": ts.URL}}, &conn); code != 201 {
		t.Fatalf("create connector: %d", code)
	}
	researcher := team["researcher"]
	if code := e.do("PATCH", "/agents/"+researcher.ID.String(), map[string]any{"tool_connector_ids": []string{conn.ID.String()}}, nil); code != 200 {
		t.Fatalf("attach server: %d", code)
	}
	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "Research", "assignee_agent_id": researcher.ID}, &task)
	cl := claim(t, e, task)
	token, err := e.store.CreateRunToken(ctx, task.ID, researcher.ID, &cl.RunID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	list, err := runMCP(t, e, token, 0).ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := alwaysLoaded(t, list.Tools)
	for name, want := range map[string]bool{"web_search": true, "complete_task": true, "notes__search_notes": false, "notes__create_page": false} {
		if has, ok := got[name]; !ok || has != want {
			t.Errorf("%s: served %v, alwaysLoad %v, want %v", name, ok, has, want)
		}
	}
}

// A self-driven agent's tools are all CueFlow's own: every one loads up front.
func TestSelfDrivenToolsAlwaysLoad(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	var rt store.Connector
	e.do("POST", "/connectors", map[string]any{"name": "Self-driven", "type": "external", "config": map[string]any{}}, &rt)
	var agent store.Agent
	if code := e.do("POST", "/agents", map[string]any{"name": "Outside researcher", "slug": "outside", "capabilities": []string{"research"},
		"runtime_connector_id": rt.ID}, &agent); code != 201 {
		t.Fatalf("create agent: %d", code)
	}
	var tok struct {
		Token string `json:"token"`
	}
	e.do("POST", "/agents/"+agent.ID.String()+"/tokens", map[string]any{"name": "laptop"}, &tok)
	list, err := e.agentMCP(ctx, tok.Token).ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := alwaysLoaded(t, list.Tools)
	if _, ok := got["web_search"]; !ok {
		t.Fatalf("web_search not offered: %v", got)
	}
	for name, has := range got {
		if !has {
			t.Errorf("%s does not load up front", name)
		}
	}
}
