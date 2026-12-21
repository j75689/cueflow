package e2e

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/j75689/cueflow/internal/config"
	"github.com/j75689/cueflow/internal/crew"
	"github.com/j75689/cueflow/internal/events"
	"github.com/j75689/cueflow/internal/hub"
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

// When another instance rebuilds a run's tool server while a connected server fails, that server's
// tools are gone from the run. The prompt, sent before, names them only under that caveat, and still
// names exactly CueFlow's own tools the rebuilt server serves.
func TestPromptCaveatsConnectorToolsAcrossInstances(t *testing.T) {
	// The connected server answers the first tools/list (instance A, at run start) and fails after.
	promptAcrossInstances(t, func(n int32) bool { return n > 1 })
}

// When a connected server fails at run start and answers when another instance rebuilds the run's
// tool server, the rebuilt server serves tools the prompt could not name. The prompt names the
// server and the prefix its tools are served under.
func TestPromptCoversConnectorToolsFailingAtRunStart(t *testing.T) {
	promptAcrossInstances(t, func(n int32) bool { return n == 1 })
}

// promptAcrossInstances runs an ACP agent whose run instance A owns and instance B serves, with a
// connected server whose nth tools/list fails when fail(n), and checks the fake agent found the
// prompt matches the tools B serves.
func promptAcrossInstances(t *testing.T, fail func(n int32) bool) {
	t.Helper()
	e := setup(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	var created, lists atomic.Int32
	notes, _ := url.Parse(notesServer(t, &created).URL)
	proxy := httputil.NewSingleHostReverseProxy(notes)
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if bytes.Contains(body, []byte(`"tools/list"`)) && fail(lists.Add(1)) {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer flaky.Close()

	b := crew.New(e.store, hub.New(e.store, logger, config.DefaultConnectorHTTPTimeout), events.NewBroker(), logger, false)
	mux := http.NewServeMux()
	mux.Handle(crew.MCPPathPrefix, b.MCPHandler(0))
	instanceB := httptest.NewServer(mux)
	defer instanceB.Close()
	e.crew.Queue = &fakeQueue{}
	e.crew.MCPBaseURL = instanceB.URL

	var conn, rt store.Connector
	if code := e.do("POST", "/connectors", map[string]any{"name": "Notes", "type": "mcp_server",
		"config": map[string]any{"endpoint_url": flaky.URL}}, &conn); code != 201 {
		t.Fatalf("create connector: %d", code)
	}
	if code := e.do("POST", "/connectors", map[string]any{"name": "Fake agent", "type": "acp_agent", "config": map[string]any{
		"preset": "custom", "command": os.Args[0], "env": map[string]any{"CUEFLOW_FAKE_ACP": "1"}, "timeout_minutes": 1,
	}}, &rt); code != 201 {
		t.Fatalf("create runtime connector: %d", code)
	}
	var agent store.Agent
	if code := e.do("POST", "/agents", map[string]any{"name": "Remote writer", "slug": "remote-writer", "capabilities": []string{"post_deliverables"},
		"runtime_connector_id": rt.ID, "tool_connector_ids": []string{conn.ID.String()}}, &agent); code != 201 {
		t.Fatalf("create agent: %d", code)
	}
	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "Write about ACP", "assignee_agent_id": agent.ID}, &task)
	e.crew.RunPending(ctx, 3)

	if lists.Load() < 2 {
		t.Fatalf("instance B never listed the connected server's tools: %d tools/list", lists.Load())
	}
	var msgs []store.TaskMessage
	e.do("GET", "/tasks/"+task.ID.String()+"/messages", nil, &msgs)
	var thread []string
	for _, m := range msgs {
		thread = append(thread, m.Kind+":"+m.Content)
	}
	if joined := strings.Join(thread, "\n"); !strings.Contains(joined, "Prompt lists the served tools.") {
		t.Fatalf("thread missing %q:\n%s", "Prompt lists the served tools.", joined)
	}
}
