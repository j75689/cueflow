package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/deliverable"
	"github.com/j75689/cueflow/internal/runner"
	"github.com/j75689/cueflow/internal/runnerapi"
	"github.com/j75689/cueflow/internal/store"
	"github.com/j75689/cueflow/internal/version"
)

// A task whose agent uses a runner_pool runtime is worked by a registered runner: the server queues
// a job, the runner claims it, runs the (fake) ACP agent locally, and the agent's tool calls reach
// CueFlow's per-run MCP server exactly as for a host-local agent.
func TestRunnerExecutesTask(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.crew.MCPBaseURL = e.api.URL

	var pool store.Connector
	if code := e.do("POST", "/connectors", map[string]any{"name": "Laptop", "type": "runner_pool", "config": map[string]any{
		"preset": "custom", "labels": []string{"fake"}, "timeout_minutes": 1,
	}}, &pool); code != 201 {
		t.Fatalf("create runner pool: %d", code)
	}
	var agent store.Agent
	if code := e.do("POST", "/agents", map[string]any{"name": "Remote writer", "slug": "remote-writer",
		"capabilities": []string{"post_deliverables"}, "runtime_connector_id": pool.ID}, &agent); code != 201 {
		t.Fatalf("create agent: %d", code)
	}

	// Register through the real API with an admin-issued token.
	var reg struct {
		Token string `json:"token"`
	}
	if code := e.do("POST", "/runners/registrations", map[string]any{"labels": []string{"fake"}}, &reg); code != 201 {
		t.Fatalf("registration: %d", code)
	}
	cfgPath := t.TempDir() + "/runner.json"
	if err := runner.Main([]string{"register", "--url", e.api.URL, "--token", reg.Token, "--name", "test-box", "--config", cfgPath}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := runner.Main([]string{"register", "--url", e.api.URL, "--token", reg.Token, "--name", "again", "--config", cfgPath + "2"}, "test"); err == nil {
		t.Fatal("a registration token must work only once")
	}
	cfg, err := runner.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Commands = map[string]string{"custom": os.Args[0]}
	cfg.Env = map[string]string{"CUEFLOW_FAKE_ACP": "1"}
	every := 1 // poll every second (the default 20 s would only make this test slow): the short-poll path
	cfg.PollInterval = &every

	var runners []store.Runner
	e.do("GET", "/runners", nil, &runners)
	if len(runners) != 1 || runners[0].Name != "test-box" || len(runners[0].Labels) != 1 || runners[0].Labels[0] != "fake" {
		t.Fatalf("runners: %+v", runners)
	}

	loopDone := make(chan error, 1)
	go func() {
		loopDone <- runner.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil))).Loop(ctx, ctx)
	}()

	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "Write about ACP", "assignee_agent_id": agent.ID}, &task)
	e.crew.RunPending(ctx, 3)

	got, _ := e.store.GetTask(ctx, task.ID)
	if got.Status != store.TaskReview || !strings.Contains(got.Result, "bash_refused=true") {
		t.Fatalf("task: %s %q", got.Status, got.Result)
	}
	e.checkFakeAgentUsage(task)
	posts, _ := e.ds.ForTask(ctx, task.ID)
	if len(posts) != 1 || posts[0].Status != deliverable.StatusPendingReview {
		t.Fatalf("draft not created by the runner's agent: %+v", posts)
	}
	var msgs []store.TaskMessage
	e.do("GET", "/tasks/"+task.ID.String()+"/messages", nil, &msgs)
	var thread []string
	for _, m := range msgs {
		thread = append(thread, m.Kind+":"+m.Content)
	}
	joined := strings.ReplaceAll(strings.Join(thread, "\n"), `\"`, `"`)
	for _, want := range []string{`Picked up by runner "test-box"`, "message:Reading the task.", "Prompt lists the served tools.", `Refused "Bash: rm -rf /"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("thread missing %q:\n%s", want, joined)
		}
	}
	var jobs []store.RunnerJob
	e.do("GET", "/tasks/"+task.ID.String()+"/runner-jobs", nil, &jobs)
	if len(jobs) != 1 || !store.JobFinished(jobs[0].Status) || jobs[0].RunnerName != "test-box" {
		t.Fatalf("jobs: %+v", jobs)
	}
	if len(e.mock.Posts()) != 0 {
		t.Fatal("a runner's agent must never publish")
	}

	// Revoking the runner stops it: its token no longer authenticates.
	e.do("DELETE", "/runners/"+runners[0].ID.String(), nil, nil)
	select {
	case err := <-loopDone:
		if err == nil {
			t.Fatal("expected the runner to stop with an error after revocation")
		}
	case <-time.After(40 * time.Second):
		t.Fatal("revoked runner kept running")
	}
}

// A runner takes only jobs whose labels it carries and whose org it serves.
func TestRunnerJobMatching(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	org, _ := e.store.DefaultOrg(ctx)
	var agent store.Agent
	e.do("POST", "/agents", map[string]any{"name": "A", "slug": "a", "capabilities": []string{"post_deliverables"}}, &agent)
	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "T", "assignee_agent_id": agent.ID}, &task)
	if _, err := e.store.CreateRunnerJob(ctx, store.NewRunnerJob{OrgID: org.ID, TaskID: task.ID, Labels: []string{"gpu", "linux"}, Payload: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	reg := func(labels ...string) *store.Runner {
		tok, _, err := e.store.CreateRegistration(ctx, labels, nil, 0, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		r, _, err := e.store.RegisterRunner(ctx, tok, "r", "t", "p", nil, 1)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if j, _ := e.store.ClaimRunnerJob(ctx, reg("linux")); j != nil {
		t.Fatal("a runner missing a required label must not get the job")
	}
	full := reg("gpu", "linux", "extra")
	j, err := e.store.ClaimRunnerJob(ctx, full)
	if err != nil || j == nil || j.Status != store.JobRunning {
		t.Fatalf("matching runner should claim: %v %+v", err, j)
	}
	if j2, _ := e.store.ClaimRunnerJob(ctx, full); j2 != nil {
		t.Fatal("a claimed job must not be handed out twice")
	}
}

// A job from a pool that matches "any" label goes to a runner with one label in common; "all" still needs
// every label; a job with no labels goes to any runner either way; a job created without saying matches all.
func TestRunnerJobLabelMatch(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	org, _ := e.store.DefaultOrg(ctx)
	var agent store.Agent
	e.do("POST", "/agents", map[string]any{"name": "A", "slug": "a", "capabilities": []string{"post_deliverables"}}, &agent)
	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "T", "assignee_agent_id": agent.ID}, &task)
	reg := func(labels ...string) *store.Runner {
		tok, _, err := e.store.CreateRegistration(ctx, labels, nil, 0, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		r, _, err := e.store.RegisterRunner(ctx, tok, "r", "t", "p", nil, 4)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	job := func(match string, labels ...string) *store.RunnerJob {
		j, err := e.store.CreateRunnerJob(ctx, store.NewRunnerJob{OrgID: org.ID, TaskID: task.ID, Labels: labels, LabelMatch: match, Payload: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	claims := func(r *store.Runner, want *store.RunnerJob) {
		t.Helper()
		got, err := e.store.ClaimRunnerJob(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case want == nil && got != nil:
			t.Fatalf("runner %v claimed job %v %v, want none", r.Labels, got.LabelMatch, got.Labels)
		case want != nil && (got == nil || got.ID != want.ID):
			t.Fatalf("runner %v claimed %+v, want the %s %v job", r.Labels, got, want.LabelMatch, want.Labels)
		}
	}
	mac, linux := reg("claude-code", "mac"), reg("linux")

	if j := job("", "gpu"); j.LabelMatch != store.LabelMatchAll {
		t.Fatalf("a job created without label_match has %q, want all", j.LabelMatch)
	} else if _, err := e.db.Update(ctx, "runner_jobs", map[string]any{"status": "canceled"}, map[string]any{"id": j.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateRunnerJob(ctx, store.NewRunnerJob{OrgID: org.ID, TaskID: task.ID, LabelMatch: "some", Payload: map[string]any{}}); err == nil {
		t.Fatal("an unknown label_match must be refused")
	}

	anyJob := job(store.LabelMatchAny, "mac", "windows")
	claims(linux, nil) // no label in common
	claims(mac, anyJob)

	allJob := job(store.LabelMatchAll, "mac", "windows")
	claims(mac, nil) // has mac, not windows
	both := reg("mac", "windows", "extra")
	claims(both, allJob)

	for _, m := range []string{store.LabelMatchAll, store.LabelMatchAny} {
		open := job(m)
		claims(linux, open)
	}

	// A row written without label_match (a job queued before the column) matches all.
	old := uuid.New()
	if err := e.db.Insert(ctx, "runner_jobs", map[string]any{"id": old, "org_id": org.ID, "task_id": task.ID,
		"labels": []string{"mac", "windows"}, "payload": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if j, _ := e.store.GetRunnerJob(ctx, old); j == nil || j.LabelMatch != store.LabelMatchAll {
		t.Fatalf("an existing job: %+v, want label_match all", j)
	}
	claims(mac, nil)
}

// Behind an access proxy (Cloudflare Access) that turns away requests without its service token, a runner
// with the token in its headers registers, claims the job, and its agent finishes the task through the
// runner's loopback proxy, without being given the token.
func TestRunnerBehindAccessProxy(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const secret = "access-s3cret"
	api, _ := url.Parse(e.api.URL)
	rp := httputil.NewSingleHostReverseProxy(api)
	rp.FlushInterval = -1
	var turnedAway atomic.Int32
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("CF-Access-Client-Id") != "id.access" || r.Header.Get("CF-Access-Client-Secret") != secret {
			turnedAway.Add(1)
			http.Redirect(w, r, "https://team.cloudflareaccess.com/cdn-cgi/access/login", http.StatusFound)
			return
		}
		rp.ServeHTTP(w, r)
	}))
	defer front.Close()

	var pool store.Connector
	e.do("POST", "/connectors", map[string]any{"name": "Behind Access", "type": "runner_pool", "config": map[string]any{
		"preset": "custom", "labels": []string{"fake"}, "timeout_minutes": 1}}, &pool)
	var agent store.Agent
	e.do("POST", "/agents", map[string]any{"name": "Remote writer", "slug": "remote-writer",
		"capabilities": []string{"post_deliverables"}, "runtime_connector_id": pool.ID}, &agent)
	var reg struct {
		Token string `json:"token"`
	}
	e.do("POST", "/runners/registrations", map[string]any{"labels": []string{"fake"}}, &reg)

	cfgPath := t.TempDir() + "/runner.json"
	t.Setenv("CUEFLOW_RUNNER_HEADERS", "CF-Access-Client-Secret: "+secret)
	if err := runner.Main([]string{"register", "--url", front.URL, "--token", reg.Token, "--name", "behind-access",
		"--header", "CF-Access-Client-Id: id.access", "--config", cfgPath}, "test"); err != nil {
		t.Fatal(err)
	}
	cfg, err := runner.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Commands = map[string]string{"custom": os.Args[0]}
	cfg.Env = map[string]string{"CUEFLOW_FAKE_ACP": "1", "FAKE_ACP_FORBID": secret}
	every := 1
	cfg.PollInterval = &every
	go func() { _ = runner.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil))).Loop(ctx, ctx) }()

	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "Write about ACP", "assignee_agent_id": agent.ID}, &task)
	e.crew.RunPending(ctx, 3)

	got, _ := e.store.GetTask(ctx, task.ID)
	if got.Status != store.TaskReview || !strings.Contains(got.Result, "bash_refused=true") {
		t.Fatalf("task: %s %q", got.Status, got.Result)
	}
	if posts, _ := e.ds.ForTask(ctx, task.ID); len(posts) != 1 {
		t.Fatalf("the agent's tool calls did not reach CueFlow: %+v", posts)
	}
	if n := turnedAway.Load(); n != 0 {
		t.Fatalf("%d requests went without the headers", n)
	}
}

// A runner's own version and concurrency are what the server stores: every claim reports them, a claim from a
// runner that predates these fields keeps what is stored, and an admin can no longer set the concurrency.
func TestRunnerReportsVersionAndConcurrency(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	tok, _, err := e.store.CreateRegistration(ctx, []string{"fake"}, nil, 0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	r, token, err := e.store.RegisterRunner(ctx, tok, "box", "1.0.0", "linux/amd64", nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	events, stop := e.server.Broker.Subscribe()
	defer stop()
	updated := func() bool {
		for {
			select {
			case ev := <-events:
				if ev.Name == "runner.updated" {
					return true
				}
			case <-time.After(200 * time.Millisecond):
				return false
			}
		}
	}
	claim := func(req runnerapi.ClaimRequest) *store.Runner {
		t.Helper()
		now := 0
		req.Protocol, req.Wait = runnerapi.ProtocolVersion, &now
		raw, _ := json.Marshal(req)
		hr, _ := http.NewRequest(http.MethodPost, e.api.URL+runnerapi.BasePath+"/jobs/claim", bytes.NewReader(raw))
		hr.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(hr)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("claim: %d", resp.StatusCode)
		}
		got, err := e.store.GetRunner(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	if got := claim(runnerapi.ClaimRequest{Version: "1.5.0", Concurrency: 4}); got.Version != "1.5.0" || got.MaxConcurrency != 4 {
		t.Fatalf("after a reporting claim: %q %d", got.Version, got.MaxConcurrency)
	}
	if !updated() {
		t.Fatal("a claim that changed the runner did not publish runner.updated")
	}
	if got := claim(runnerapi.ClaimRequest{Version: "1.5.0", Concurrency: 4}); got.Version != "1.5.0" || got.MaxConcurrency != 4 {
		t.Fatalf("after the same report: %q %d", got.Version, got.MaxConcurrency)
	}
	if updated() {
		t.Fatal("a claim that changed nothing published runner.updated")
	}
	if got := claim(runnerapi.ClaimRequest{}); got.Version != "1.5.0" || got.MaxConcurrency != 4 {
		t.Fatalf("a claim without the fields changed the stored values: %q %d", got.Version, got.MaxConcurrency)
	}
	if got := claim(runnerapi.ClaimRequest{Concurrency: 40}); got.MaxConcurrency != store.MaxRunnerConcurrency || got.Version != "1.5.0" {
		t.Fatalf("concurrency 40: %q %d, want it clamped to %d", got.Version, got.MaxConcurrency, store.MaxRunnerConcurrency)
	}
	if got := claim(runnerapi.ClaimRequest{Concurrency: -3}); got.MaxConcurrency != 1 {
		t.Fatalf("concurrency -3: %d, want 1", got.MaxConcurrency)
	}

	var patched store.Runner
	if code := e.do("PATCH", "/runners/"+r.ID.String(), map[string]any{"name": "renamed", "max_concurrency": 9}, &patched); code != 200 {
		t.Fatalf("patch: %d", code)
	}
	if patched.Name != "renamed" || patched.MaxConcurrency != 1 {
		t.Fatalf("PATCH must not set max_concurrency: %+v", patched)
	}
}

// The Runners API shows how each runner's version compares with the server's, and the register and claim
// answers that accept a runner tell it the version the server expects; a 426 does not.
func TestRunnersVersionStatus(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	want := map[string]runnerapi.VersionStatus{
		"old": runnerapi.VersionOutdated, "same": runnerapi.VersionCurrent, "blank": runnerapi.VersionUnknown,
		"garbage": runnerapi.VersionUnknown, "future": runnerapi.VersionNewer,
	}
	versions := map[string]string{"old": "0.1.0", "same": version.Version, "blank": "", "garbage": "garbage", "future": "99.0.0"}
	var oldID uuid.UUID
	var oldToken string
	for name, v := range versions {
		tok, _, err := e.store.CreateRegistration(ctx, nil, nil, 0, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		r, token, err := e.store.RegisterRunner(ctx, tok, name, v, "linux/amd64", nil, 1)
		if err != nil {
			t.Fatal(err)
		}
		if name == "old" {
			oldID, oldToken = r.ID, token
		}
	}
	type view struct {
		Name            string                  `json:"name"`
		Version         string                  `json:"version"`
		ExpectedVersion string                  `json:"expected_version"`
		Outdated        bool                    `json:"outdated"`
		VersionStatus   runnerapi.VersionStatus `json:"version_status"`
	}
	var runners []view
	if code := e.do("GET", "/runners", nil, &runners); code != 200 || len(runners) != len(want) {
		t.Fatalf("runners: %d %+v", code, runners)
	}
	for _, r := range runners {
		if r.VersionStatus != want[r.Name] || r.Outdated != (want[r.Name] == runnerapi.VersionOutdated) || r.ExpectedVersion != version.Version {
			t.Errorf("%s (version %q): %+v, want status %s against %s", r.Name, r.Version, r, want[r.Name], version.Version)
		}
	}
	var patched view
	if code := e.do("PATCH", "/runners/"+oldID.String(), map[string]any{"name": "old-renamed"}, &patched); code != 200 {
		t.Fatalf("patch: %d", code)
	}
	if patched.Name != "old-renamed" || !patched.Outdated || patched.VersionStatus != runnerapi.VersionOutdated || patched.ExpectedVersion != version.Version {
		t.Fatalf("PATCH answer: %+v", patched)
	}

	post := func(path, token string, body any) *http.Response {
		t.Helper()
		raw, _ := json.Marshal(body)
		hr, _ := http.NewRequest(http.MethodPost, e.api.URL+runnerapi.BasePath+path, bytes.NewReader(raw))
		if token != "" {
			hr.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(hr)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	now := 0
	if resp := post("/jobs/claim", oldToken, runnerapi.ClaimRequest{Protocol: runnerapi.ProtocolVersion, Wait: &now}); resp.StatusCode != http.StatusNoContent ||
		resp.Header.Get(runnerapi.ExpectedVersionHeader) != version.Version {
		t.Fatalf("claim: %d, header %q", resp.StatusCode, resp.Header.Get(runnerapi.ExpectedVersionHeader))
	}
	org, _ := e.store.DefaultOrg(ctx)
	var agent store.Agent
	e.do("POST", "/agents", map[string]any{"name": "A", "slug": "a", "capabilities": []string{"post_deliverables"}}, &agent)
	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "T", "assignee_agent_id": agent.ID}, &task)
	if _, err := e.store.CreateRunnerJob(ctx, store.NewRunnerJob{OrgID: org.ID, TaskID: task.ID, Payload: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if resp := post("/jobs/claim", oldToken, runnerapi.ClaimRequest{Protocol: runnerapi.ProtocolVersion, Wait: &now}); resp.StatusCode != http.StatusOK ||
		resp.Header.Get(runnerapi.ExpectedVersionHeader) != version.Version {
		t.Fatalf("claim with a job: %d, header %q", resp.StatusCode, resp.Header.Get(runnerapi.ExpectedVersionHeader))
	}
	if resp := post("/jobs/claim", oldToken, runnerapi.ClaimRequest{Protocol: 0, Wait: &now}); resp.StatusCode != http.StatusUpgradeRequired ||
		resp.Header.Get(runnerapi.ExpectedVersionHeader) != "" {
		t.Fatalf("old protocol claim: %d, header %q", resp.StatusCode, resp.Header.Get(runnerapi.ExpectedVersionHeader))
	}
	if resp := post("/jobs/claim", "nope", runnerapi.ClaimRequest{Protocol: runnerapi.ProtocolVersion, Wait: &now}); resp.StatusCode != http.StatusUnauthorized ||
		resp.Header.Get(runnerapi.ExpectedVersionHeader) != "" {
		t.Fatalf("unauthorized claim: %d, header %q", resp.StatusCode, resp.Header.Get(runnerapi.ExpectedVersionHeader))
	}
	tok, _, err := e.store.CreateRegistration(ctx, nil, nil, 0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if resp := post("/register", "", runnerapi.RegisterRequest{Token: tok, Name: "new", Protocol: 0}); resp.StatusCode != http.StatusUpgradeRequired ||
		resp.Header.Get(runnerapi.ExpectedVersionHeader) != "" {
		t.Fatalf("old protocol register: %d, header %q", resp.StatusCode, resp.Header.Get(runnerapi.ExpectedVersionHeader))
	}
	if resp := post("/register", "", runnerapi.RegisterRequest{Token: tok, Name: "new", Protocol: runnerapi.ProtocolVersion}); resp.StatusCode != http.StatusCreated ||
		resp.Header.Get(runnerapi.ExpectedVersionHeader) != version.Version {
		t.Fatalf("register: %d, header %q", resp.StatusCode, resp.Header.Get(runnerapi.ExpectedVersionHeader))
	}
}

// A job goes to the highest-priority runner that could take it now (active, online, matching, with a free
// slot); a lower one takes it when no such runner exists or once the job waited RunnerPriorityGrace. Equal
// priorities race as before, and runners still take the oldest job they may.
func TestRunnerPriority(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	org, _ := e.store.DefaultOrg(ctx)
	var agent store.Agent
	e.do("POST", "/agents", map[string]any{"name": "A", "slug": "a", "capabilities": []string{"post_deliverables"}}, &agent)
	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "T", "assignee_agent_id": agent.ID}, &task)
	regN := func(priority, concurrency int, labels ...string) *store.Runner {
		tok, _, err := e.store.CreateRegistration(ctx, labels, nil, priority, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		r, _, err := e.store.RegisterRunner(ctx, tok, "r", "t", "p", nil, concurrency)
		if err != nil {
			t.Fatal(err)
		}
		if r.Priority != priority {
			t.Fatalf("registered with priority %d, runner has %d", priority, r.Priority)
		}
		return r
	}
	reg := func(priority int, labels ...string) *store.Runner { return regN(priority, 1, labels...) }
	jobM := func(match string, labels ...string) *store.RunnerJob {
		j, err := e.store.CreateRunnerJob(ctx, store.NewRunnerJob{OrgID: org.ID, TaskID: task.ID, Labels: labels, LabelMatch: match, Payload: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	job := func(labels ...string) *store.RunnerJob { return jobM(store.LabelMatchAll, labels...) }
	update := func(table string, id uuid.UUID, set map[string]any) {
		t.Helper()
		if _, err := e.db.Update(ctx, table, set, map[string]any{"id": id}); err != nil {
			t.Fatal(err)
		}
	}
	claims := func(r *store.Runner, want *store.RunnerJob) {
		t.Helper()
		got, err := e.store.ClaimRunnerJob(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case want == nil && got != nil:
			t.Fatalf("priority %d runner claimed %v, want none", r.Priority, got.Labels)
		case want != nil && (got == nil || got.ID != want.ID):
			t.Fatalf("priority %d runner claimed %+v, want the %v job", r.Priority, got, want.Labels)
		}
	}

	// 1. Both match with free slots: the higher one gets it.
	a, b := reg(10, "c1"), reg(0, "c1")
	j := job("c1")
	claims(b, nil)
	claims(a, j)

	// 2. The higher one is at its concurrency limit.
	a, b = reg(10, "c2"), reg(0, "c2")
	claims(a, job("c2"))
	claims(b, job("c2"))

	// 3. The higher one is offline.
	a, b = reg(10, "c3"), reg(0, "c3")
	update("runners", a.ID, map[string]any{"last_seen_at": time.Now().Add(-store.RunnerOnlineWindow - time.Minute)})
	claims(b, job("c3"))

	// 4. The higher one is inactive.
	a, b = reg(10, "c4"), reg(0, "c4")
	update("runners", a.ID, map[string]any{"is_active": false})
	claims(b, job("c4"))

	// 5. The higher one looks free, but the job has waited past the grace.
	_, b = reg(10, "c5"), reg(0, "c5")
	j = job("c5")
	claims(b, nil)
	update("runner_jobs", j.ID, map[string]any{"created_at": time.Now().Add(-store.RunnerPriorityGrace - time.Second)})
	claims(b, j)

	// 6. The higher one does not match: other labels, or another org.
	_, b = reg(10, "x6"), reg(0, "c6")
	claims(b, job("c6"))
	a, b = reg(10, "c6o"), reg(0, "c6o")
	other := []uuid.UUID{uuid.New()}
	if _, err := e.store.UpdateRunner(ctx, a.ID, store.RunnerPatch{OrgIDs: &other}); err != nil {
		t.Fatal(err)
	}
	claims(b, job("c6o"))

	// 7. Equal priority: the first to claim wins, as before.
	a, b = reg(0, "c7"), reg(0, "c7")
	claims(b, job("c7"))
	claims(a, job("c7"))

	// 8. Oldest first: b passes over the old job it defers to a and takes a newer one a cannot match.
	a, b = reg(10, "c8"), reg(0, "c8", "n8")
	old, newer := job("c8"), job("c8", "n8")
	claims(b, newer)
	claims(a, old)

	// 9. The higher one matches only through label_match any.
	a, b = reg(10, "c9x"), reg(0, "c9x", "c9y")
	j = jobM(store.LabelMatchAny, "c9x", "c9y")
	claims(b, nil)
	claims(a, j)

	// 10. The higher one has two slots: with one in use it is still free, so the lower one defers; with
	// both in use the lower one takes the job.
	a, b = regN(10, 2, "c10"), reg(0, "c10")
	claims(a, job("c10"))
	j = job("c10")
	claims(b, nil)
	claims(a, j)
	claims(b, job("c10"))

	// 11. The API.
	var r store.Runner
	for _, bad := range []any{101, -101, "high", 1.5} {
		if code := e.do("PATCH", "/runners/"+a.ID.String(), map[string]any{"priority": bad}, nil); code != http.StatusBadRequest {
			t.Fatalf("PATCH priority %v: %d, want 400", bad, code)
		}
	}
	if code := e.do("PATCH", "/runners/"+uuid.New().String(), map[string]any{"priority": 5}, nil); code != http.StatusNotFound {
		t.Fatalf("PATCH an unknown runner: %d, want 404", code)
	}
	if code := e.do("PATCH", "/runners/"+a.ID.String(), map[string]any{"priority": 5}, &r); code != http.StatusOK || r.Priority != 5 {
		t.Fatalf("PATCH priority 5: %d %d", code, r.Priority)
	}
	var list []store.Runner
	e.do("GET", "/runners", nil, &list)
	found := false
	for _, x := range list {
		if x.ID == a.ID {
			found = x.Priority == 5
		}
	}
	if !found {
		t.Fatal("GET /runners does not show priority 5")
	}
	register := func(body map[string]any) (*store.Runner, int) {
		var out struct {
			Token string `json:"token"`
		}
		code := e.do("POST", "/runners/registrations", body, &out)
		if code != http.StatusCreated {
			return nil, code
		}
		r, _, err := e.store.RegisterRunner(ctx, out.Token, "r", "t", "p", nil, 1)
		if err != nil {
			t.Fatal(err)
		}
		return r, code
	}
	if r, code := register(map[string]any{"priority": -7}); r == nil || r.Priority != -7 {
		t.Fatalf("registration with priority -7: %d %+v", code, r)
	}
	if r, code := register(map[string]any{}); r == nil || r.Priority != 0 {
		t.Fatalf("registration without priority: %d %+v", code, r)
	}
	if _, code := register(map[string]any{"priority": 101}); code != http.StatusBadRequest {
		t.Fatalf("registration with priority 101: %d, want 400", code)
	}
}

// systemd's default KillMode=control-group signals the agents together with the runner. The runner then drains,
// but its agent is gone: the job ends canceled, as it did before the drain, not failed and retried.
func TestRunnerStoppedWithItsAgents(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	agent, cfg := runnerAgent(t, e)
	pidFile := t.TempDir() + "/agent.pid"
	cfg.Env["CUEFLOW_FAKE_ACP_DELAY"] = "20s"
	cfg.Env["CUEFLOW_FAKE_ACP_PIDFILE"] = pidFile
	claims, stopClaims := context.WithCancel(ctx)
	jobs_, cancelJobs := context.WithCancel(ctx)
	defer stopClaims()
	defer cancelJobs()
	loopDone := make(chan error, 1)
	go func() {
		loopDone <- runner.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil))).Loop(claims, jobs_)
	}()

	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "Write about ACP", "assignee_agent_id": agent.ID}, &task)
	crewDone := make(chan error, 1)
	go func() { crewDone <- e.crew.HandleCrew(ctx) }()
	pid := 0
	for deadline := time.Now().Add(15 * time.Second); pid == 0 && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		raw, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(string(raw))
	}
	if pid == 0 {
		t.Fatal("the agent did not start")
	}
	time.Sleep(time.Second) // the agent is in its prompt
	stopClaims()            // the runner's first SIGTERM
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-loopDone:
	case <-time.After(30 * time.Second):
		t.Fatal("Loop did not return")
	}
	select {
	case <-crewDone:
	case <-time.After(30 * time.Second):
		t.Fatal("the delivery did not return")
	}

	runs, _ := e.store.ListAgentRuns(ctx, task.ID)
	var js []store.RunnerJob
	e.do("GET", "/tasks/"+task.ID.String()+"/runner-jobs", nil, &js)
	thread := threadText(t, e, task.ID.String())
	if len(runs) != 1 || runs[0].Status != "CANCELED" || len(js) != 1 || js[0].Status != store.JobCanceled ||
		!strings.Contains(thread, "Runner box shut down before this job finished") {
		t.Fatalf("runs %+v, jobs %+v:\n%s", runs, js, thread)
	}
}
