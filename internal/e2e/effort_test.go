package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/connector"
	"github.com/j75689/cueflow/internal/llm"
	"github.com/j75689/cueflow/internal/runner"
	"github.com/j75689/cueflow/internal/runnerapi"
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

// A level the provider refuses fails the call like any other error, and the run records no effort:
// no call applied it.
func TestEffortRefusedByTheProvider(t *testing.T) {
	e, team := crewSetup(t)
	writer := team["writer"]
	useEffortLLM(t, e, "", writer)
	e.do("PATCH", "/agents/"+writer.ID.String(), map[string]any{"effort": "low"}, nil)
	setFail(t, func(llm.Request) error { return errors.New("llm: HTTP 400: reasoning_effort") })
	task := newTask(t, e, "Write", writer)
	runAll(e)
	if got := outcomes(t, e, task); got != "error" || runEfforts(t, e, task) != "[]" {
		t.Fatalf("runs %s, efforts %s", got, runEfforts(t, e, task))
	}
}

// An acp_agent agent's effort is set through the agent's thought_level option and recorded; a level
// the agent doesn't offer fails the run, listing the levels, and so does an agent that confirms
// another level than the one set.
func TestEffortOnACPAgent(t *testing.T) {
	e := setup(t)
	e.crew.MCPBaseURL = e.api.URL
	runtime := func(name string, env map[string]any) store.Connector {
		t.Helper()
		var rt store.Connector
		if code := e.do("POST", "/connectors", map[string]any{"name": name, "type": "acp_agent", "config": map[string]any{
			"preset": "custom", "command": os.Args[0], "env": env, "timeout_minutes": 1,
		}}, &rt); code != 201 {
			t.Fatalf("create runtime connector: %d", code)
		}
		return rt
	}
	rt := runtime("Fake agent", map[string]any{"CUEFLOW_FAKE_ACP": "1"})
	run := func(effort string) (store.Task, *store.AgentRun) {
		t.Helper()
		var agent store.Agent
		if code := e.do("POST", "/agents", map[string]any{"name": "Remote " + effort + " " + rt.Name, "capabilities": []string{"post_deliverables"},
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
	rt = runtime("Clamping agent", map[string]any{"CUEFLOW_FAKE_ACP": "1", "CUEFLOW_FAKE_ACP_EFFORT": "low"})
	if _, r := run("high"); r.Effort != "" || r.Outcome != "error" || !strings.Contains(r.Error, `effort "high" was set but the agent confirmed "low"`) {
		t.Fatalf("clamped: run effort %q, outcome %s, error %q", r.Effort, r.Outcome, r.Error)
	}
}

// An effort the external agent doesn't offer fails the same way on every run, so it is not
// auto-recovered, on acp_agent as on runner_pool: one failed run, and the task waits for a human with
// the error in its thread.
func TestEffortNotOfferedFailsWithoutRetry(t *testing.T) {
	const want = `effort "high" was set but the agent confirmed "low"`
	check := func(t *testing.T, e *env, task store.Task) {
		t.Helper()
		if got := outcomes(t, e, task); got != "error" || status(t, e, task) != store.TaskWaitingHuman {
			t.Fatalf("runs %s, status %s", got, status(t, e, task))
		}
		if thread := taskMessages(t, e, task.ID.String()); !strings.Contains(thread, want) || strings.Contains(thread, "Auto-recover") {
			t.Fatalf("thread:\n%s", thread)
		}
	}
	t.Run("acp_agent", func(t *testing.T) {
		e := setup(t)
		e.crew.MCPBaseURL = e.api.URL
		var rt store.Connector
		if code := e.do("POST", "/connectors", map[string]any{"name": "Clamping agent", "type": "acp_agent", "config": map[string]any{
			"preset": "custom", "command": os.Args[0], "env": map[string]any{"CUEFLOW_FAKE_ACP": "1", "CUEFLOW_FAKE_ACP_EFFORT": "low"}, "timeout_minutes": 1,
		}}, &rt); code != 201 {
			t.Fatalf("create runtime connector: %d", code)
		}
		var agent store.Agent
		if code := e.do("POST", "/agents", map[string]any{"name": "Remote", "capabilities": []string{}, "runtime_connector_id": rt.ID,
			"effort": "high", "auto_recover": 3}, &agent); code != 201 {
			t.Fatalf("create agent: %d", code)
		}
		task := newTask(t, e, "Clamped", &agent)
		runAll(e)
		check(t, e, task)
	})
	t.Run("runner_pool", func(t *testing.T) {
		e := setup(t)
		agent, cfg := runnerAgent(t, e)
		cfg.Env = map[string]string{"CUEFLOW_FAKE_ACP": "1", "CUEFLOW_FAKE_ACP_EFFORT": "low"}
		e.do("PATCH", "/agents/"+agent.ID.String(), map[string]any{"effort": "high", "auto_recover": 3}, nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = runner.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil))).Loop(ctx, ctx) }()
		task := newTask(t, e, "Clamped", &agent)
		runAll(e)
		check(t, e, task)
	})
}

// On runner_pool, the runner that ran the job judges what its agent offers: when its own Efforts pin
// isn't offered, the task waits for a human even though another runner in the pool could run it.
func TestEffortNotOfferedOnOneRunnerOfAPool(t *testing.T) {
	e := setup(t)
	agent, cfg := runnerAgent(t, e)
	cfg.Env = map[string]string{"CUEFLOW_FAKE_ACP": "1"}
	e.do("PATCH", "/agents/"+agent.ID.String(), map[string]any{"effort": "high", "auto_recover": 3}, nil)
	serve := func(cfg runner.Config) context.CancelFunc {
		ctx, cancel := context.WithCancel(context.Background())
		go func() { _ = runner.New(&cfg, slog.New(slog.NewTextHandler(io.Discard, nil))).Loop(ctx, ctx) }()
		return cancel
	}

	pinned := *cfg
	pinned.Efforts = map[string]string{"custom": "max"}
	stop := serve(pinned)
	task := newTask(t, e, "Pinned", &agent)
	e.crew.RunPending(context.Background(), 1)
	stop()
	defer serve(*cfg)()
	runAll(e)

	if got := outcomes(t, e, task); got != "error" || status(t, e, task) != store.TaskWaitingHuman {
		t.Fatalf("runs %s, status %s", got, status(t, e, task))
	}
	if r, _ := onlyRun(t, e, task); !strings.Contains(r.Error, `effort "max" is not offered by this agent for this model`) {
		t.Fatalf("error %q", r.Error)
	}
}

// onlyRun is the task's only run and the payload of its runner job (decoded: PostgreSQL keeps it as
// jsonb, which doesn't keep the JSON's spacing).
func onlyRun(t *testing.T, e *env, task store.Task) (*store.AgentRun, map[string]any) {
	t.Helper()
	ctx := context.Background()
	runs, _ := e.store.ListAgentRuns(ctx, task.ID)
	if len(runs) != 1 {
		t.Fatalf("runs: %d", len(runs))
	}
	job, err := e.store.RunnerJobForRun(ctx, runs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(job.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return runs[0], payload
}

// A runner_pool job carries the agent's effort (none when blank); the runner sets it, or its own pin
// for the preset, and the run records what the runner reports.
func TestEffortOnRunnerPool(t *testing.T) {
	e := setup(t)
	agent, cfg := runnerAgent(t, e)
	cfg.Env = map[string]string{"CUEFLOW_FAKE_ACP": "1"}
	serve := func(cfg runner.Config, title string) store.Task {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { _ = runner.New(&cfg, slog.New(slog.NewTextHandler(io.Discard, nil))).Loop(ctx, ctx) }()
		task := newTask(t, e, title, &agent)
		e.crew.RunPending(ctx, 3)
		return task
	}

	task := serve(*cfg, "Blank")
	if r, payload := onlyRun(t, e, task); r.Effort != "" || payload["effort"] != nil || status(t, e, task) != store.TaskReview {
		t.Fatalf("blank: run effort %q, job %s, task %s (%s)", r.Effort, payload, status(t, e, task), r.Error)
	}

	e.do("PATCH", "/agents/"+agent.ID.String(), map[string]any{"effort": "high"}, nil)
	task = serve(*cfg, "High")
	if r, payload := onlyRun(t, e, task); r.Effort != "high" || payload["effort"] != "high" || status(t, e, task) != store.TaskReview {
		t.Fatalf("high: run effort %q, job %s, task %s (%s)", r.Effort, payload, status(t, e, task), r.Error)
	}

	pinned := *cfg
	pinned.Efforts = map[string]string{"custom": "low"}
	task = serve(pinned, "Pinned")
	if r, _ := onlyRun(t, e, task); r.Effort != "low" || status(t, e, task) != store.TaskReview {
		t.Fatalf("pinned: run effort %q, task %s (%s)", r.Effort, status(t, e, task), r.Error)
	}

	clamped := *cfg
	clamped.Env = map[string]string{"CUEFLOW_FAKE_ACP": "1", "CUEFLOW_FAKE_ACP_EFFORT": "low"}
	task = serve(clamped, "Clamped")
	if r, _ := onlyRun(t, e, task); r.Effort != "" || r.Outcome != "error" || !strings.Contains(r.Error, `effort "high" was set but the agent confirmed "low"`) {
		t.Fatalf("clamped: run effort %q, outcome %s, error %q", r.Effort, r.Outcome, r.Error)
	}
}

// A runner from before effort support ignores the job's effort and reports none: the run records no
// effort, and the thread says the effort wasn't confirmed.
func TestEffortOnAnOldRunner(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent, cfg := runnerAgent(t, e) // this test plays the old runner itself
	e.do("PATCH", "/agents/"+agent.ID.String(), map[string]any{"effort": "high"}, nil)
	post := runnerPost(t, cfg)
	task := newTask(t, e, "Old runner", &agent)
	done := make(chan struct{})
	go func() { e.crew.RunPending(ctx, 1); close(done) }()

	job := claimJob(t, post)
	if job.Effort != "high" {
		t.Fatalf("job effort %q (id %q)", job.Effort, job.ID)
	}
	// What a runner without the field sends.
	post("/jobs/"+job.ID+"/complete", map[string]any{"stop_reason": "end_turn", "final_text": "Done.", "agent_name": "old-agent 1.0"}, nil)
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the run didn't finish")
	}
	r, _ := onlyRun(t, e, task)
	if r.Effort != "" || r.Status == "FAILED" {
		t.Fatalf("run: effort %q, status %s (%s)", r.Effort, r.Status, r.Error)
	}
	msgs, _ := e.store.TaskMessages(ctx, task.ID)
	found := false
	for _, m := range msgs {
		found = found || m.Kind == "status" && m.Content == "The runner did not confirm effort high (it may predate effort support); the agent used its default."
	}
	if !found {
		t.Fatal("no note in the thread")
	}
}

// runnerPost posts to the runner API as the runner cfg, decoding a 200 answer into out.
func runnerPost(t *testing.T, cfg *runner.Config) func(path string, in, out any) {
	return func(path string, in, out any) {
		t.Helper()
		raw, _ := json.Marshal(in)
		req, _ := http.NewRequest(http.MethodPost, cfg.URL+runnerapi.BasePath+path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK && out != nil {
			_ = json.NewDecoder(resp.Body).Decode(out)
		}
	}
}

// claimJob claims the next job through post, waiting up to 10s for one.
func claimJob(t *testing.T, post func(path string, in, out any)) runnerapi.Job {
	t.Helper()
	var job runnerapi.Job
	wait := 0
	for deadline := time.Now().Add(10 * time.Second); job.ID == "" && time.Now().Before(deadline); {
		post("/jobs/claim", runnerapi.ClaimRequest{Protocol: runnerapi.ProtocolVersion, Wait: &wait}, &job)
		time.Sleep(100 * time.Millisecond)
	}
	return job
}

// A runner from before the permanent field reports only the error's text, so an effort it couldn't
// set is auto-recovered as it was before.
func TestEffortNotOfferedOnAnOldRunnerIsRetried(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent, cfg := runnerAgent(t, e) // this test plays the old runner itself
	e.do("PATCH", "/agents/"+agent.ID.String(), map[string]any{"effort": "high", "auto_recover": 1}, nil)
	post := runnerPost(t, cfg)
	task := newTask(t, e, "Old runner", &agent)
	done := make(chan struct{})
	go func() { e.crew.RunPending(ctx, 1); close(done) }()

	job := claimJob(t, post)
	if job.ID == "" {
		t.Fatal("no job")
	}
	post("/jobs/"+job.ID+"/complete", map[string]any{"error": `select effort: effort "high" was set but the agent confirmed "low"`}, nil)
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the run didn't finish")
	}
	if r, _ := onlyRun(t, e, task); r.Outcome != "retry" || status(t, e, task) != store.TaskTodo {
		t.Fatalf("run outcome %s, task %s (%s)", r.Outcome, status(t, e, task), r.Error)
	}
}
