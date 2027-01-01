package e2e

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/connector"
	"github.com/j75689/cueflow/internal/llm"
	"github.com/j75689/cueflow/internal/store"
)

// effortLLM is the script model with an effort setting of its own, like anthropic's or openai's.
type effortLLM struct {
	scriptLLM
	effort string
}

func (m effortLLM) Effort() string { return m.effort }

func init() {
	connector.Register(connector.Spec{Type: "effort_llm", Kind: connector.KindLLM, Name: "Effort LLM",
		Fields: []connector.Field{{Key: "effort", Label: "Effort", Type: connector.FieldString}}},
		func(cfg connector.Config, _ connector.Env) (connector.Instance, error) {
			return effortLLM{effort: cfg.String("effort")}, nil
		})
}

// useEffortLLM points the agents at a new effort_llm connector whose own effort is connEffort.
func useEffortLLM(t *testing.T, e *env, connEffort string, agents ...*store.Agent) {
	t.Helper()
	conn, err := e.store.CreateConnector(context.Background(), "Effort LLM", "effort_llm", true, map[string]any{"effort": connEffort})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		if code := e.do("PATCH", "/agents/"+a.ID.String(), map[string]any{"llm_connector_id": conn.ID}, nil); code != 200 {
			t.Fatalf("llm_connector_id: %d", code)
		}
	}
}

func runEfforts(t *testing.T, e *env, task store.Task) string {
	t.Helper()
	runs, err := e.store.ListAgentRuns(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := ""
	for _, r := range runs {
		out += "[" + r.Effort + "]"
	}
	return out
}

// An agent's effort (#206) is stored lowercased, blank by default, and a run records the effort it used.
func TestEffortInTheStore(t *testing.T) {
	e, team := crewSetup(t)
	ctx := context.Background()
	writer := team["writer"]
	if writer.Effort != "" {
		t.Fatalf("a new agent has effort %q, want ''", writer.Effort)
	}

	writer.Effort = "  XHigh "
	got, err := e.store.UpdateAgent(ctx, writer)
	if err != nil || got.Effort != "xhigh" {
		t.Fatalf("update: %+v %v", got, err)
	}
	if got, _ := e.store.GetAgent(ctx, writer.ID); got.Effort != "xhigh" {
		t.Fatalf("read back %q", got.Effort)
	}
	for _, bad := range []string{"very high", "-low", "a/b", "x234567890123456789012345678901234"} {
		writer.Effort = bad
		var invalid *store.ValidationError
		if _, err := e.store.UpdateAgent(ctx, writer); !errors.As(err, &invalid) {
			t.Fatalf("effort %q: %v, want a validation error", bad, err)
		}
	}
	org, _ := e.store.DefaultOrg(ctx)
	created, err := e.store.CreateAgent(ctx, &store.Agent{OrgID: org.ID, Name: "Fast", Effort: "Low"})
	if err != nil || created.Effort != "low" {
		t.Fatalf("create: %+v %v", created, err)
	}

	task := newTask(t, e, "Effort", writer)
	run, err := e.store.StartAgentRun(ctx, uuid.New(), task.ID, writer.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := e.store.GetAgentRun(ctx, run.ID); r.Effort != "" {
		t.Fatalf("a started run has effort %q", r.Effort)
	}
	run.Status, run.Outcome, run.Model, run.Effort = "COMPLETED", "complete", "m", "xhigh"
	if err := e.store.FinishAgentRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.store.GetAgentRun(ctx, run.ID); r.Effort != "xhigh" || r.Model != "m" {
		t.Fatalf("finished run: model %q effort %q", r.Model, r.Effort)
	}
}

// PATCH /agents/{id} sets effort, "" clears it, a bad shape is a 400, and leaving it out keeps it.
func TestEffortInTheAPI(t *testing.T) {
	e, team := crewSetup(t)
	path := "/agents/" + team["writer"].ID.String()
	var a store.Agent
	if code := e.do("PATCH", path, map[string]any{"effort": "High"}, &a); code != 200 || a.Effort != "high" {
		t.Fatalf("set: %d %q", code, a.Effort)
	}
	if code := e.do("PATCH", path, map[string]any{"max_turns": 9}, &a); code != 200 || a.Effort != "high" {
		t.Fatalf("effort left out: %d %q", code, a.Effort)
	}
	if code := e.do("PATCH", path, map[string]any{"effort": "very high"}, nil); code != 400 {
		t.Fatalf("bad effort: %d", code)
	}
	if code := e.do("PATCH", path, map[string]any{"effort": ""}, &a); code != 200 || a.Effort != "" {
		t.Fatalf("clear: %d %q", code, a.Effort)
	}
	if code := e.do("POST", "/agents", map[string]any{"name": "Fast", "effort": "low"}, &a); code != 201 || a.Effort != "low" {
		t.Fatalf("create: %d %q", code, a.Effort)
	}
}

// Two agents on one connector run with different efforts: each model call carries the agent's, and
// the run records the effort used (the agent's, else the connector's).
func TestEffortPerAgentOnOneConnector(t *testing.T) {
	e, team := crewSetup(t)
	writer, editor := team["writer"], team["editor"]
	useEffortLLM(t, e, "medium", writer, editor)
	if code := e.do("PATCH", "/agents/"+writer.ID.String(), map[string]any{"effort": "low"}, nil); code != 200 {
		t.Fatalf("effort: %d", code)
	}
	var mu sync.Mutex
	sent := map[string]string{}
	setScript(t, func(t *testing.T, req llm.Request) llm.Message {
		mu.Lock()
		sent[whoAmI(req.System)] = req.Effort
		mu.Unlock()
		return calls("complete_task", map[string]any{"summary": "Done."})
	})
	wTask, eTask := newTask(t, e, "Write", writer), newTask(t, e, "Edit", editor)
	runAll(e)
	if sent["writer"] != "low" || sent["editor"] != "" {
		t.Fatalf("efforts sent: %v", sent)
	}
	if got := runEfforts(t, e, wTask); got != "[low]" {
		t.Fatalf("writer runs: %s", got)
	}
	if got := runEfforts(t, e, eTask); got != "[medium]" {
		t.Fatalf("editor runs (the connector's effort): %s", got)
	}
}

// Blank everywhere sends no effort and records none.
func TestEffortBlank(t *testing.T) {
	e, team := crewSetup(t)
	writer := team["writer"]
	useEffortLLM(t, e, "", writer)
	var got []string
	setScript(t, func(t *testing.T, req llm.Request) llm.Message {
		got = append(got, req.Effort)
		return calls("complete_task", map[string]any{"summary": "Done."})
	})
	task := newTask(t, e, "Write", writer)
	runAll(e)
	if len(got) != 1 || got[0] != "" || runEfforts(t, e, task) != "[]" {
		t.Fatalf("sent %q, runs %s", got, runEfforts(t, e, task))
	}
}

// A level the connector knows it doesn't have fails the run at once: no auto-recover retry, and the
// run records no effort.
func TestEffortUnsupportedFailsWithoutRetry(t *testing.T) {
	e, team := crewSetup(t)
	writer := team["writer"]
	useEffortLLM(t, e, "high", writer)
	setAutoRecover(t, e, writer, 3)
	e.do("PATCH", "/agents/"+writer.ID.String(), map[string]any{"effort": "ultra"}, nil)
	setFail(t, func(req llm.Request) error {
		return fmt.Errorf("fake: %w %q: offers low, high", llm.ErrUnsupportedEffort, req.Effort)
	})
	setScript(t, func(t *testing.T, req llm.Request) llm.Message {
		t.Error("the model was called")
		return llm.Message{}
	})
	task := newTask(t, e, "Write", writer)
	runAll(e)
	runs, _ := e.store.ListAgentRuns(context.Background(), task.ID)
	if got := outcomes(t, e, task); got != "error" || runEfforts(t, e, task) != "[]" || runs[0].Error != `fake: unsupported effort "ultra": offers low, high` {
		t.Fatalf("runs %s, efforts %s, error %q", got, runEfforts(t, e, task), runs[0].Error)
	}
}

// An acp_agent agent's effort is set through the agent's thought_level option and recorded; a level
// the agent doesn't offer fails the run, listing the levels.
func TestEffortOnACPAgent(t *testing.T) {
	e := setup(t)
	e.crew.MCPBaseURL = e.api.URL
	var rt store.Connector
	if code := e.do("POST", "/connectors", map[string]any{"name": "Fake agent", "type": "acp_agent", "config": map[string]any{
		"preset": "custom", "command": os.Args[0], "env": map[string]any{"CUEFLOW_FAKE_ACP": "1"}, "timeout_minutes": 1,
	}}, &rt); code != 201 {
		t.Fatalf("create runtime connector: %d", code)
	}
	run := func(effort string) (store.Task, *store.AgentRun) {
		t.Helper()
		var agent store.Agent
		if code := e.do("POST", "/agents", map[string]any{"name": "Remote " + effort, "capabilities": []string{"post_deliverables"},
			"runtime_connector_id": rt.ID, "effort": effort}, &agent); code != 201 {
			t.Fatalf("create agent: %d", code)
		}
		task := newTask(t, e, "Effort "+effort, &agent)
		e.crew.RunPending(context.Background(), 3)
		runs, _ := e.store.ListAgentRuns(context.Background(), task.ID)
		if len(runs) != 1 {
			t.Fatalf("runs: %d", len(runs))
		}
		return task, runs[0]
	}
	if task, r := run("high"); r.Effort != "high" || r.Model != "fake-acp-agent 1.0" || status(t, e, task) != store.TaskReview {
		t.Fatalf("high: run effort %q model %q, task %s (%s)", r.Effort, r.Model, status(t, e, task), r.Error)
	}
	if _, r := run(""); r.Effort != "" || r.Outcome != "complete" {
		t.Fatalf("blank: run effort %q, outcome %s (%s)", r.Effort, r.Outcome, r.Error)
	}
	if _, r := run("max"); r.Effort != "" || r.Outcome != "error" || !strings.Contains(r.Error, `effort "max" is not offered by this agent for this model; available: low, high`) {
		t.Fatalf("max: run effort %q, outcome %s, error %q", r.Effort, r.Outcome, r.Error)
	}
}
