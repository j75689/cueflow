package crew

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/j75689/cueflow/internal/guard"
	"github.com/j75689/cueflow/internal/llm"
	"github.com/j75689/cueflow/internal/mcpx"
	"github.com/j75689/cueflow/internal/version"
)

// MCPPathPrefix is where per-run tool servers are mounted on CueFlow's HTTP server.
const MCPPathPrefix = "/mcp/run/"

// mcpRun is the tool server for one external-agent run. The random token in its URL is the only
// credential: it is created when the run starts, scoped to that task and agent's capabilities,
// and removed when the run ends.
type mcpRun struct {
	env    *runEnv
	server *mcp.Server
	token  string
	turn   chan struct{} // serializes tool calls within a run (counters, outcome): see acquire
	turnOK sync.Once
	done   chan struct{}
	once   sync.Once
	// born is when this instance learned of the run (for pruning runs it does not own).
	born time.Time
	// tools and connectorTools are the names the server serves, CueFlow's own and a connected MCP
	// server's, for the prompt (toolsNote); downServers are the connected servers that failed to list
	// theirs (agentTools).
	tools, connectorTools, downServers []string
}

type mcpRegistry struct {
	mu   sync.Mutex
	runs map[string]*mcpRun
}

func (r *mcpRegistry) get(token string) *mcpRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs[token]
}

func (r *mcpRegistry) put(token string, run *mcpRun) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs == nil {
		r.runs = map[string]*mcpRun{}
	}
	// Runs this instance only serves on behalf of another's waiter are never unregistered by an
	// owner here; drop the old ones so the map cannot grow without bound.
	for k, v := range r.runs {
		if time.Since(v.born) > runTokenTTL {
			delete(r.runs, k)
		}
	}
	r.runs[token] = run
}

func (r *mcpRegistry) remove(token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.runs, token)
}

// runTokenTTL bounds the life of a run's MCP credential (longer than any run timeout).
const runTokenTTL = 2 * time.Hour

// outcomeRecord is an outcome as stored with the run's token, so any instance can read it.
type outcomeRecord struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// alwaysLoad asks Claude Code to load a tool up front rather than defer it behind its tool search: a
// search that misses makes the model conclude a granted tool does not exist. CueFlow's own tools carry
// it; a connected MCP server's tools stay deferred.
var alwaysLoad = mcp.Meta{"anthropic/alwaysLoad": true}

// newMCPRun exposes env's tools as an MCP server for the run identified by token.
func (c *Crew) newMCPRun(ctx context.Context, env *runEnv, token string) *mcpRun {
	run := &mcpRun{env: env, token: token, done: make(chan struct{}), born: time.Now()}
	srv := mcp.NewServer(&mcp.Implementation{Name: "cueflow", Version: version.Version}, &mcp.ServerOptions{Capabilities: mcpx.StatelessCapabilities()})
	mcpx.KeepToolAnswers(srv)
	byName := map[string]tool{}
	tools, down := c.agentTools(ctx, env.agent)
	run.downServers = down
	for _, t := range tools {
		t := t
		byName[t.name] = t
		mt := &mcp.Tool{Name: t.name, Description: t.description, InputSchema: t.schema}
		if t.external {
			run.connectorTools = append(run.connectorTools, t.name)
		} else {
			run.tools = append(run.tools, t.name)
			mt.Meta = alwaysLoad
		}
		srv.AddTool(mt,
			func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return run.call(ctx, c, byName, t.name, req.Params.Arguments), nil
			})
	}
	run.server = srv
	return run
}

// registerMCPRun gives a run its tool server and returns the token for its URL. The credential is
// recorded in the database, so any instance can serve the run's tool calls and a terminal call
// made on another instance still ends this one's wait. Call the returned func when the run ends.
func (c *Crew) registerMCPRun(ctx context.Context, env *runEnv) (string, *mcpRun, func()) {
	token, err := c.store.CreateRunToken(ctx, env.task.ID, env.agent.ID, env.runID, runTokenTTL)
	if err != nil {
		// Without the database record only this instance can serve the run: fine locally.
		c.logger.Warn("record run token", "err", err)
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		token = hex.EncodeToString(b)
	}
	run := c.newMCPRun(ctx, env, token)
	c.mcp.put(token, run)
	if c.Queue != nil {
		go c.watchOutcome(ctx, run)
	}
	return token, run, func() {
		c.mcp.remove(token)
		dctx, cancel := c.detached(ctx)
		defer cancel()
		_ = c.store.DeleteRunToken(dctx, token)
	}
}

// watchOutcome notices a terminal tool call that another instance served and ends the wait.
func (c *Crew) watchOutcome(ctx context.Context, run *mcpRun) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-run.done:
			return
		case <-t.C:
		}
		rt, err := c.store.RunTokenByPlain(ctx, run.token)
		if err != nil || len(rt.Outcome) == 0 {
			continue
		}
		var rec outcomeRecord
		if json.Unmarshal(rt.Outcome, &rec) != nil {
			continue
		}
		select { // a tool call may hold the turn; it may also be the one that ends the run
		case run.turnCh() <- struct{}{}:
		case <-ctx.Done():
			return
		case <-run.done:
			return
		}
		if run.env.outcome == nil {
			run.env.outcome = &outcome{kind: rec.Kind, text: rec.Text}
		}
		run.release()
		run.once.Do(func() { close(run.done) })
		return
	}
}

// lookupMCPRun finds a run's tool server: here if this instance owns the run, otherwise rebuilt
// from the database record.
func (c *Crew) lookupMCPRun(ctx context.Context, token string) *mcpRun {
	if run := c.mcp.get(token); run != nil {
		return run
	}
	rt, err := c.store.RunTokenByPlain(ctx, token)
	if err != nil {
		return nil
	}
	task, err := c.store.GetTask(ctx, rt.TaskID)
	if err != nil {
		return nil
	}
	agent, err := c.store.GetAgent(ctx, rt.AgentID)
	if err != nil {
		return nil
	}
	env := &runEnv{c: c, task: task, agent: agent, runID: rt.RunID}
	run := c.newMCPRun(ctx, env, token)
	var rec outcomeRecord
	if len(rt.Outcome) > 0 && json.Unmarshal(rt.Outcome, &rec) == nil {
		env.outcome = &outcome{kind: rec.Kind, text: rec.Text}
		run.once.Do(func() { close(run.done) })
	}
	c.mcp.put(token, run)
	return run
}

// toolTurnWait bounds how long a tool call waits for the run's previous one: past a connector call's
// usual limit (externalCallTimeout), so a call queued behind one does not fail for nothing, and well
// under the request timeout (CUEFLOW_MCP_REQUEST_TIMEOUT), and it ends requestBudgetMargin before the
// request's deadline when that comes first. An agent calls tools in parallel, and each call waiting
// holds a request slot.
var toolTurnWait = externalCallTimeout + 30*time.Second

// acquire takes the run's turn, giving up when ctx ends; release gives it back.
func (r *mcpRun) acquire(ctx context.Context) bool {
	select {
	case r.turnCh() <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// tryAcquire takes the run's turn if it is free.
func (r *mcpRun) tryAcquire() bool {
	select {
	case r.turnCh() <- struct{}{}:
		return true
	default:
		return false
	}
}

func (r *mcpRun) release() { <-r.turnCh() }

func (r *mcpRun) turnCh() chan struct{} {
	r.turnOK.Do(func() { r.turn = make(chan struct{}, 1) })
	return r.turn
}

func (r *mcpRun) call(ctx context.Context, c *Crew, byName map[string]tool, name string, args json.RawMessage) *mcp.CallToolResult {
	// Over MCP the request's deadline bounds the wait for the turn, not the tool: a built-in tool runs
	// to the end. The wait ends requestBudgetMargin early, so its answer still reaches the agent.
	wait := toolTurnWait
	at, byRequest := mcpx.RequestDeadline(ctx)
	if byRequest && time.Until(at)-requestBudgetMargin < wait {
		wait = time.Until(at) - requestBudgetMargin
	}
	ended := func() bool { return ctx.Err() != nil || byRequest && !time.Now().Before(at) }
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	ok := r.tryAcquire() || r.acquire(waitCtx)
	cancel()
	if ok && ended() { // the turn came as the request's time ran out: don't start the tool
		r.release()
		ok = false
	}
	if !ok {
		text := "Timed out waiting for this run's previous tool call to finish; try again."
		if ended() {
			text = "This request's time ran out before this tool call could run; it was not run."
		}
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
	}
	defer r.release()
	select {
	case <-r.done:
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{
			Text: "This task run has already finished; stop working."}}}
	default:
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	out, isErr := c.execTool(guard.WithAgent(ctx), r.env, byName, llm.ToolCall{ID: uuid.NewString(), Name: name, Arguments: args})
	if r.env.outcome != nil {
		octx, cancel := c.detached(ctx)
		_ = c.store.SetRunTokenOutcome(octx, r.token, outcomeRecord{Kind: r.env.outcome.kind, Text: r.env.outcome.text})
		cancel()
		r.once.Do(func() { close(r.done) })
	}
	return &mcp.CallToolResult{IsError: isErr, Content: []mcp.Content{&mcp.TextContent{Text: out}}}
}

// MCPHandler serves every active run's tool server under MCPPathPrefix, from any instance. maxRequest bounds
// one request (see mcpx.Stateless).
func (c *Crew) MCPHandler(maxRequest time.Duration) http.Handler {
	h := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		if run := c.lookupMCPRun(r.Context(), tokenFromPath(r.URL.Path)); run != nil {
			return run.server
		}
		return nil
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	serve := mcpx.Stateless(h, maxRequest) // no request held open (Cloud Run bills one, and each takes a slot)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c.lookupMCPRun(r.Context(), tokenFromPath(r.URL.Path)) == nil {
			http.Error(w, "unknown or finished run", http.StatusNotFound)
			return
		}
		serve.ServeHTTP(w, r)
	})
}

func tokenFromPath(p string) string {
	return strings.Trim(strings.TrimPrefix(p, MCPPathPrefix), "/")
}
