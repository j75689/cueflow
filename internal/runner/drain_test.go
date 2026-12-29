package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/j75689/cueflow/internal/acpdrive"
	"github.com/j75689/cueflow/internal/runnerapi"
)

func TestShutdownGrace(t *testing.T) {
	const base = `{"url":"https://x","token":"t"`
	for _, c := range []struct {
		name, body, env string
		want            time.Duration
	}{
		{"20 minutes by default", base + `}`, "", 20 * time.Minute},
		{"set in the file", base + `,"shutdown_grace":60}`, "", time.Minute},
		{"0 cancels at once", base + `,"shutdown_grace":0}`, "", 0},
		{"the environment wins", base + `,"shutdown_grace":60}`, "5", 5 * time.Second},
		{"the environment can make it 0", base + `}`, "0", 0},
		{"the longest a Duration holds", base + `,"shutdown_grace":9223372036}`, "", 9223372036 * time.Second},
		{"the longest a Duration holds, from the environment", base + `}`, "9223372036", 9223372036 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("CUEFLOW_RUNNER_SHUTDOWN_GRACE", c.env)
			cfg, err := LoadConfig(writeConfig(t, c.body+"\n"))
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.shutdownGrace(); got != c.want {
				t.Errorf("shutdownGrace = %s, want %s", got, c.want)
			}
		})
	}
	// Past what a Duration holds, the grace would wrap around to a negative one and cancel jobs at once.
	for _, bad := range []string{"soon", "-1", "1.5", "9223372037", "9223372036854775807", "9223372036854775808"} {
		t.Setenv("CUEFLOW_RUNNER_SHUTDOWN_GRACE", bad)
		if _, err := LoadConfig(writeConfig(t, base+"}")); err == nil {
			t.Errorf("CUEFLOW_RUNNER_SHUTDOWN_GRACE=%q was accepted", bad)
		}
	}
	t.Setenv("CUEFLOW_RUNNER_SHUTDOWN_GRACE", "")
	for _, bad := range []string{"-5", `"20m"`, "1.5", "9223372037", "9223372036854775807"} {
		if _, err := LoadConfig(writeConfig(t, base+`,"shutdown_grace":`+bad+"}")); err == nil {
			t.Errorf(`"shutdown_grace":%s in the file was accepted`, bad)
		}
	}
}

// Compose must give the runner its shutdown grace, plus a minute for the agents to stop and the jobs to report,
// before it kills the container.
func TestComposeStopGracePeriod(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/runner/docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\s+stop_grace_period:\s*(\S+)`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("deploy/runner/docker-compose.yml sets no stop_grace_period: Docker would kill a draining runner after 10 s")
	}
	if d, err := time.ParseDuration(string(m[1])); err != nil || d < DefaultShutdownGrace+time.Minute {
		t.Fatalf("stop_grace_period: %s, want at least %s (the shutdown grace plus a minute)", m[1], DefaultShutdownGrace+time.Minute)
	}
}

// jobServer hands out its jobs, then has no work; it records claims, events and completions.
type jobServer struct {
	mu        sync.Mutex
	jobs      []runnerapi.Job
	expected  string // the X-CueFlow-Expected-Version header on claims, if set
	claimed   int
	refuse    func(http.ResponseWriter) // answers events and completions instead, if set
	refused   int
	events    map[string][]runnerapi.Event
	completed map[string]runnerapi.CompleteRequest
}

func (s *jobServer) start(t *testing.T) *httptest.Server {
	s.events, s.completed = map[string][]runnerapi.Event{}, map[string]runnerapi.CompleteRequest{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		parts := strings.Split(r.URL.Path, "/") // /api/runner/v1/jobs/{id}/{what}
		switch what := parts[len(parts)-1]; what {
		case "claim":
			_, _ = io.Copy(io.Discard, r.Body)
			s.claimed++
			if s.expected != "" {
				w.Header().Set(runnerapi.ExpectedVersionHeader, s.expected)
			}
			if len(s.jobs) == 0 {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			job := s.jobs[0]
			s.jobs = s.jobs[1:]
			_ = json.NewEncoder(w).Encode(job)
			return
		case "events", "complete":
			if s.refuse != nil {
				s.refused++
				s.refuse(w)
				return
			}
		}
		switch what := parts[len(parts)-1]; what {
		case "events":
			var req runnerapi.EventsRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			s.events[parts[len(parts)-2]] = append(s.events[parts[len(parts)-2]], req.Events...)
		case "complete":
			var req runnerapi.CompleteRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			s.completed[parts[len(parts)-2]] = req
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func (s *jobServer) claims() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimed
}

// system returns the system events job id sent.
func (s *jobServer) system(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, e := range s.events[id] {
		if e.Kind == "system" {
			out = append(out, e.Content)
		}
	}
	return strings.Join(out, "\n")
}

// fakeJobs replaces job execution: each job says it started, then runs until release is closed (and ends
// normally) or its context ends (and is canceled).
func fakeJobs(t *testing.T) (started <-chan string, release chan struct{}) {
	ch, rel := make(chan string, 10), make(chan struct{})
	executeJob = func(_ *Runner, ctx context.Context, job runnerapi.Job, _ *sink) acpdrive.Result {
		ch <- job.ID
		select {
		case <-rel:
			return acpdrive.Result{StopReason: "end_turn"}
		case <-ctx.Done():
			return acpdrive.Result{Canceled: true}
		}
	}
	t.Cleanup(func() { executeJob = (*Runner).execute })
	return ch, rel
}

// drainSetup starts a runner with two jobs to run and waits until both run.
func drainSetup(t *testing.T, grace int) (srv *jobServer, claims, jobs context.Context, stopClaims, cancelJobs context.CancelFunc, release chan struct{}, loopDone chan error) {
	t.Helper()
	srv = &jobServer{jobs: []runnerapi.Job{{ID: "job-a"}, {ID: "job-b"}}}
	started, release := fakeJobs(t)
	every := 1
	cfg := &Config{URL: srv.start(t).URL, Token: "t", Name: "box", Concurrency: 2, PollInterval: &every, ShutdownGrace: &grace}
	claims, stopClaims = context.WithCancel(context.Background())
	jobs, cancelJobs = context.WithCancel(context.Background())
	t.Cleanup(stopClaims)
	t.Cleanup(cancelJobs)
	loopDone = make(chan error, 1)
	go func() { loopDone <- New(cfg, slog.New(slog.DiscardHandler)).Loop(claims, jobs) }()
	for range 2 {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("the two jobs did not start")
		}
	}
	return
}

// Told to stop, a runner takes no new work but lets its running jobs finish, then returns.
func TestDrainFinishesRunningJobs(t *testing.T) {
	srv, _, _, stopClaims, _, release, loopDone := drainSetup(t, 60)
	stopClaims()
	select {
	case err := <-loopDone:
		t.Fatalf("Loop returned with jobs still running: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if n := srv.claims(); n != 2 {
		t.Fatalf("claims = %d, want only the 2 that got the jobs", n)
	}
	close(release)
	select {
	case err := <-loopDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Loop did not return once the jobs finished")
	}
	if n := srv.claims(); n != 2 {
		t.Fatalf("claims = %d after the stop, want 2", n)
	}
	for _, id := range []string{"job-a", "job-b"} {
		srv.mu.Lock()
		res, ok := srv.completed[id]
		srv.mu.Unlock()
		if !ok || res.Canceled || res.StopReason != "end_turn" {
			t.Errorf("%s completion: %+v (reported %v), want a normal end", id, res, ok)
		}
		if sys := srv.system(id); !strings.Contains(sys, "Runner box is shutting down") || !strings.Contains(sys, "up to 1m0s") {
			t.Errorf("%s thread was not told about the shutdown: %q", id, sys)
		}
	}
}

// When the grace is over (or on a second signal), the jobs still running are canceled and say why.
func TestDrainGraceCancelsJobs(t *testing.T) {
	srv, _, _, stopClaims, cancelJobs, _, loopDone := drainSetup(t, 60)
	sigs := make(chan os.Signal, 2)
	go drainOnSignal(sigs, 100*time.Millisecond, stopClaims, cancelJobs, slog.New(slog.DiscardHandler))
	sigs <- os.Interrupt
	select {
	case err := <-loopDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Loop did not return after the grace")
	}
	for _, id := range []string{"job-a", "job-b"} {
		srv.mu.Lock()
		res, ok := srv.completed[id]
		srv.mu.Unlock()
		if !ok || !res.Canceled {
			t.Errorf("%s completion: %+v (reported %v), want canceled", id, res, ok)
		}
		if sys := srv.system(id); !strings.Contains(sys, "Runner box shut down before this job finished") {
			t.Errorf("%s thread was not told the job was canceled by the shutdown: %q", id, sys)
		}
	}
}

// A runner revoked while it drains stops its agents, as its jobs are canceled on the server. Any other failed
// report leaves them running: the server or an access proxy may be back for the next one.
func TestRevokedWhileDraining(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		stops  bool
	}{
		{"revoked", http.StatusUnauthorized, `{"error":{"code":"runner_revoked","message":"missing, invalid or revoked runner token"}}`, true},
		{"older server", http.StatusUnauthorized, `{"error":{"code":"unauthorized","message":"missing, invalid or revoked runner token"}}`, false},
		{"access proxy", http.StatusUnauthorized, `<html>log in</html>`, false},
		{"server error", http.StatusInternalServerError, `{"error":{"code":"internal","message":"internal error"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _, stopClaims, _, release, loopDone := drainSetup(t, 60)
			srv.mu.Lock()
			srv.refuse = func(w http.ResponseWriter) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}
			srv.mu.Unlock()
			stopClaims() // the shutdown notice is what the jobs report next
			if tc.stops {
				select {
				case <-loopDone:
				case <-time.After(8 * time.Second):
					t.Fatal("the jobs of a revoked runner kept running")
				}
				return
			}
			for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				srv.mu.Lock()
				n := srv.refused
				srv.mu.Unlock()
				if n >= 2 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the jobs did not report")
				}
			}
			srv.mu.Lock()
			srv.refuse = nil
			srv.mu.Unlock()
			time.Sleep(200 * time.Millisecond)
			close(release)
			select {
			case <-loopDone:
			case <-time.After(5 * time.Second):
				t.Fatal("Loop did not return once the jobs finished")
			}
			for _, id := range []string{"job-a", "job-b"} {
				if res := srv.completed[id]; res.Canceled || res.StopReason != "end_turn" {
					t.Errorf("%s completion: %+v, want a normal end", id, res)
				}
			}
		})
	}
}

// A service manager that signals the whole process tree ends the agent along with the runner: while the runner
// drains, that job is reported canceled by the shutdown. An agent killed while the runner is not stopping failed.
func TestKilledAgentIsCanceledWhileDraining(t *testing.T) {
	for _, draining := range []bool{true, false} {
		srv := &jobServer{jobs: []runnerapi.Job{{ID: "job-a"}}}
		claims, stopClaims := context.WithCancel(context.Background())
		defer stopClaims()
		executeJob = func(*Runner, context.Context, runnerapi.Job, *sink) acpdrive.Result {
			if draining {
				stopClaims()
			}
			return acpdrive.Result{Killed: true, Err: errors.New("ACP prompt: peer disconnected before response")}
		}
		t.Cleanup(func() { executeJob = (*Runner).execute })
		grace := 60
		cfg := &Config{URL: srv.start(t).URL, Token: "t", Name: "box", Concurrency: 1, ShutdownGrace: &grace}
		New(cfg, slog.New(slog.DiscardHandler)).runJob(claims, context.Background(), runnerapi.Job{ID: "job-a"})
		res, sys := srv.completed["job-a"], srv.system("job-a")
		if canceled := res.Canceled && res.Error == "" && strings.Contains(sys, "Runner box shut down before this job finished"); canceled != draining {
			t.Errorf("draining %v: completion %+v, system events %q", draining, res, sys)
		}
		if !draining && (res.Canceled || res.Error == "") {
			t.Errorf("not draining: completion %+v, want the failure", res)
		}
	}
}

func TestDrainOnSignal(t *testing.T) {
	type calls struct{ claims, jobs, returned chan struct{} }
	start := func(grace time.Duration) (chan os.Signal, calls) {
		sigs := make(chan os.Signal, 2)
		c := calls{make(chan struct{}), make(chan struct{}), make(chan struct{})}
		go func() {
			drainOnSignal(sigs, grace, func() { close(c.claims) }, func() { close(c.jobs) }, slog.New(slog.DiscardHandler))
			close(c.returned)
		}()
		return sigs, c
	}
	within := func(ch chan struct{}, d time.Duration) bool {
		select {
		case <-ch:
			return true
		case <-time.After(d):
			return false
		}
	}

	sigs, c := start(300 * time.Millisecond)
	sigs <- os.Interrupt
	if !within(c.claims, time.Second) {
		t.Fatal("the first signal did not stop claiming")
	}
	if within(c.jobs, 100*time.Millisecond) {
		t.Fatal("jobs were canceled before the grace was over")
	}
	if !within(c.jobs, time.Second) {
		t.Fatal("jobs were not canceled when the grace was over")
	}
	if within(c.returned, 100*time.Millisecond) {
		t.Fatal("returned (so a next signal stops the process) while the canceled jobs may still be reporting")
	}
	sigs <- os.Interrupt
	if !within(c.returned, time.Second) {
		t.Fatal("did not return on the second signal")
	}

	sigs, c = start(time.Hour)
	sigs <- os.Interrupt
	sigs <- os.Interrupt
	if !within(c.claims, time.Second) || !within(c.jobs, time.Second) || !within(c.returned, time.Second) {
		t.Fatal("a second signal did not cancel the jobs at once")
	}

	sigs, c = start(0)
	sigs <- os.Interrupt
	if !within(c.claims, time.Second) || !within(c.jobs, time.Second) {
		t.Fatal("with no grace the first signal did not cancel the jobs")
	}
	if within(c.returned, 100*time.Millisecond) {
		t.Fatal("with no grace, returned on the first signal: a second one would stop the process while jobs report")
	}
	sigs <- os.Interrupt
	if !within(c.returned, time.Second) {
		t.Fatal("with no grace, did not return on the second signal")
	}
}

// An idle runner stops at once, even waiting between polls.
func TestIdleRunnerStopsAtOnce(t *testing.T) {
	srv := &jobServer{}
	cfg := &Config{URL: srv.start(t).URL, Token: "t", Concurrency: 1} // polls every 20 s
	claims, stopClaims := context.WithCancel(context.Background())
	loopDone := make(chan error, 1)
	go func() { loopDone <- New(cfg, slog.New(slog.DiscardHandler)).Loop(claims, context.Background()) }()
	for srv.claims() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	stopClaims()
	select {
	case err := <-loopDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("an idle runner did not stop at once")
	}
}

// A runner older than the server says so once, however many claims tell it; a current one, or a server that
// does not say, never.
func TestOutdatedWarningOnce(t *testing.T) {
	for _, c := range []struct {
		name, expected string
		want           int
	}{
		{"older", "99.0.0", 1},
		{"current", "1.0.0", 0},
		{"server does not say", "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := &jobServer{expected: c.expected}
			never := 0 // long polling: the stand-in answers at once, so claims follow each other quickly
			cfg := &Config{URL: srv.start(t).URL, Token: "t", Concurrency: 1, PollInterval: &never, Version: "1.0.0"}
			var logs syncBuffer
			ctx, cancel := context.WithCancel(context.Background())
			loopDone := make(chan error, 1)
			go func() { loopDone <- New(cfg, slog.New(slog.NewTextHandler(&logs, nil))).Loop(ctx, ctx) }()
			for srv.claims() < 3 {
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			<-loopDone
			if n := strings.Count(logs.String(), "this runner is older than the server"); n != c.want {
				t.Fatalf("warnings = %d, want %d:\n%s", n, c.want, logs.String())
			}
			if c.want == 1 && !strings.Contains(logs.String(), "version=1.0.0 expected=99.0.0") {
				t.Fatalf("the warning does not name both versions:\n%s", logs.String())
			}
		})
	}
}

// register says once that the runner is older than the server; a current one, or a server that does not say,
// not at all.
func TestRegisterSaysOutdatedOnce(t *testing.T) {
	for _, c := range []struct {
		name, expected string
		want           int
	}{
		{"older", "99.0.0", 1},
		{"current", "1.0.0", 0},
		{"server does not say", "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if c.expected != "" {
					w.Header().Set(runnerapi.ExpectedVersionHeader, c.expected)
				}
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(runnerapi.RegisterResponse{Token: "cfr_x", RunnerID: "r1", Name: "box"})
			}))
			defer ts.Close()
			t.Setenv("CUEFLOW_RUNNER_HEADERS", "")
			out := captureStdout(t, func() error {
				return Main([]string{"register", "--url", ts.URL, "--token", "cfreg", "--config", t.TempDir() + "/runner.json"}, "1.0.0")
			})
			if n := strings.Count(out, "is older than the server"); n != c.want {
				t.Fatalf("lines = %d, want %d:\n%s", n, c.want, out)
			}
			if c.want == 1 && !strings.Contains(out, "This runner (v1.0.0) is older than the server (v99.0.0)") {
				t.Fatalf("the line does not name both versions:\n%s", out)
			}
		})
	}
}
