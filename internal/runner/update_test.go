package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/j75689/cueflow/internal/runnerapi"
)

// updateServer is CueFlow for the update tests: claims hand out its jobs, then no work, and carry the update
// request offer while it is set; update reports are recorded.
type updateServer struct {
	mu       sync.Mutex
	offer    [2]string // target, request id
	jobs     []runnerapi.Job
	claimed  int
	reports  []runnerapi.UpdateReport
	failNext bool // answer claims 500 (no confirmation)
	noReport bool // answer update reports 500
	refused  int  // reports answered 500
}

func (s *updateServer) start(t *testing.T) string {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/jobs/claim"):
			_, _ = io.Copy(io.Discard, r.Body)
			if s.failNext {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			s.claimed++
			if s.offer[0] != "" {
				w.Header().Set(runnerapi.UpdateHeader, s.offer[0])
				w.Header().Set(runnerapi.UpdateIDHeader, s.offer[1])
			}
			if len(s.jobs) == 0 {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_ = json.NewEncoder(w).Encode(s.jobs[0])
			s.jobs = s.jobs[1:]
			return
		case strings.HasSuffix(r.URL.Path, "/update"):
			if s.noReport {
				s.refused++
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			var rep runnerapi.UpdateReport
			_ = json.NewDecoder(r.Body).Decode(&rep)
			s.reports = append(s.reports, rep)
			if rep.State != runnerapi.UpdatePending {
				s.offer = [2]string{} // the server stops asking once the runner reports
			}
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

func (s *updateServer) states() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.reports {
		out = append(out, r.State)
	}
	return out
}

func (s *updateServer) claims() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimed
}

// keepsClaiming checks that the runner claims again (it polls every second).
func (s *updateServer) keepsClaiming(t *testing.T) {
	t.Helper()
	n := s.claims()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if s.claims() > n {
			return
		}
	}
	t.Error("the runner stopped claiming")
}

// wait waits for a report of state and returns it.
func (s *updateServer) wait(t *testing.T, state string) runnerapi.UpdateReport {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for _, r := range s.reports {
			if r.State == state {
				s.mu.Unlock()
				return r
			}
		}
		s.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s report; got %v", state, s.states())
	return runnerapi.UpdateReport{}
}

// testSig is the fake release signature over sums that the replaced verifyRelease accepts.
func testSig(sums []byte) []byte {
	h := sha256.Sum256(sums)
	return []byte("signed:" + hex.EncodeToString(h[:]))
}

// release is a fake GitHub release of version v.
type release struct {
	mu                sync.Mutex
	binary, sums, sig []byte
	hits              atomic.Int32
}

// newRelease serves release v, whose binary is a script that prints `cueflow v` for `version`, and points the
// runner at it; signatures are testSig.
func newRelease(t *testing.T, v string) *release {
	t.Helper()
	rel := &release{}
	rel.set([]byte("#!/bin/sh\necho 'cueflow " + v + "'\n"))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel.hits.Add(1)
		rel.mu.Lock()
		defer rel.mu.Unlock()
		files := map[string][]byte{"/v" + v + "/SHA256SUMS": rel.sums, "/v" + v + "/SHA256SUMS.sigstore.json": rel.sig,
			"/v" + v + "/" + assetName(): rel.binary}
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(ts.Close)
	oldBase, oldVerify := releaseBase, verifyRelease
	releaseBase = ts.URL
	verifyRelease = func(_ string, sig, sums []byte, _ string) error {
		if string(sig) != string(testSig(sums)) {
			return errors.New("bad signature")
		}
		return nil
	}
	t.Cleanup(func() { releaseBase, verifyRelease = oldBase, oldVerify })
	return rel
}

// set makes binary the release's binary, listed and signed in its SHA256SUMS; the caller holds rel.mu once the
// release is served.
func (rel *release) set(binary []byte) {
	h := sha256.Sum256(binary)
	rel.binary = binary
	rel.sums = []byte(strings.Repeat("0", 64) + "  cueflow-plan9-mips\n" + hex.EncodeToString(h[:]) + "  " + assetName() + "\n")
	rel.sig = testSig(rel.sums)
}

type execCall struct {
	path        string
	argv        []string
	exe, prev   string
	rec         updateRecord
	recFileRead bool
}

var errExecStub = errors.New("exec stubbed out")

// stubExec records the runner's re-exec, with what the executable and update.json then hold, and fails it.
func stubExec(t *testing.T, statePath string) <-chan execCall {
	ch := make(chan execCall, 4)
	execve = func(path string, argv []string) error {
		exe, _ := os.ReadFile(path)
		prev, _ := os.ReadFile(path + ".prev")
		c := execCall{path: path, argv: argv, exe: string(exe), prev: string(prev)}
		if raw, err := os.ReadFile(statePath); err == nil {
			c.recFileRead = json.Unmarshal(raw, &c.rec) == nil
		}
		ch <- c
		return errExecStub
	}
	t.Cleanup(func() { execve = syscallExec })
	return ch
}

var syscallExec = execve

// updateBox is a runner on a machine with its own config dir and executable.
type updateBox struct {
	srv                *updateServer
	cfg                *Config
	dir, exe           string
	claims             context.Context
	stopClaims         context.CancelFunc
	r                  *Runner
	u                  *updater
	execs              <-chan execCall
	out                *syncBuffer
	loopDone           chan error
	cfgPath, statePath string
	args               []string // of `runner run`
}

func newUpdateBox(t *testing.T, version, mode string, srv *updateServer) *updateBox {
	t.Helper()
	b := &updateBox{srv: srv, dir: t.TempDir(), out: &syncBuffer{}}
	if err := os.Mkdir(filepath.Join(b.dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	b.exe = filepath.Join(b.dir, "bin", "cueflow")
	if err := os.WriteFile(b.exe, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	b.cfgPath, b.statePath = filepath.Join(b.dir, "runner.json"), filepath.Join(b.dir, "update.json")
	every := 1
	b.cfg = &Config{URL: srv.start(t), Token: "t", Name: "box", Concurrency: 2, PollInterval: &every, Version: version, updateMode: mode}
	b.execs = stubExec(t, b.statePath)
	oldOut := stdout
	stdout = b.out
	t.Cleanup(func() { stdout = oldOut })
	b.restart()
	return b
}

// restart is a new process of the runner on the same machine (one at a time).
func (b *updateBox) restart() {
	b.claims, b.stopClaims = context.WithCancel(context.Background())
	b.r = New(b.cfg, slog.New(slog.DiscardHandler))
	b.u = newUpdater(b.r, b.args, b.cfgPath, b.exe, b.stopClaims)
}

// loop runs the runner's loop until it is stopped; the test's end stops it.
func (b *updateBox) loop(t *testing.T) {
	b.loopDone = make(chan error, 1)
	ended := make(chan struct{})
	jobs, cancelJobs := context.WithCancel(context.Background())
	t.Cleanup(func() {
		b.stopClaims()
		cancelJobs()
		<-ended
	})
	go func() {
		defer close(ended)
		b.loopDone <- b.r.Loop(b.claims, jobs)
	}()
}

func (b *updateBox) file(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(b.dir, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(raw)
}

func (b *updateBox) record(t *testing.T) updateRecord {
	t.Helper()
	var rec updateRecord
	if raw := b.file(t, "update.json"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			t.Fatal(err)
		}
	}
	return rec
}

// An outdated binary runner downloads and verifies the server's version while it works, finishes its running
// jobs, swaps the binaries and re-execs itself with the same arguments.
func TestUpdateBinary(t *testing.T) {
	rel := newRelease(t, "9.9.9")
	started, release := fakeJobs(t)
	srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}, jobs: []runnerapi.Job{{ID: "job-a"}}}
	b := newUpdateBox(t, "1.0.0", updateBinary, srv)
	b.loop(t)
	<-started // the claim answer (200) that handed out job-a carried the request
	srv.wait(t, runnerapi.UpdateDraining)
	select {
	case err := <-b.loopDone:
		t.Fatalf("the loop ended with a job still running: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if got := b.file(t, "bin/cueflow"); got != "old binary" {
		t.Fatalf("swapped before the drain: %q", got)
	}
	if got := b.file(t, "bin/cueflow.new"); got != string(rel.binary) {
		t.Fatalf("cueflow.new = %q, want the release's binary", got)
	}
	close(release)
	if err := <-b.loopDone; err != nil {
		t.Fatal(err)
	}
	err := b.u.finish()
	var c execCall
	select {
	case c = <-b.execs:
	default:
		t.Fatal("finish did not re-exec")
	}
	if c.path != b.exe || !slices.Equal(c.argv, os.Args) {
		t.Errorf("re-exec %s %q, want %s %q", c.path, c.argv, b.exe, os.Args)
	}
	if c.exe != string(rel.binary) || c.prev != "old binary" {
		t.Errorf("at the re-exec the executable is %q and .prev %q", c.exe, c.prev)
	}
	if !c.recFileRead || c.rec.Phase != phaseSwapped || c.rec.Target != "9.9.9" || c.rec.From != "1.0.0" || c.rec.RequestID != "req-1" || c.rec.SwappedAt == nil {
		t.Errorf("update.json at the re-exec: %+v", c.rec)
	}
	// The stub's exec failed: the old binary is put back and the update reported failed.
	if err != nil || b.file(t, "bin/cueflow") != "old binary" {
		t.Errorf("after a failed exec: %v, executable %q", err, b.file(t, "bin/cueflow"))
	}
	want := []string{runnerapi.UpdateDownloading, runnerapi.UpdateDraining, runnerapi.UpdateRestarting, runnerapi.UpdateFailed}
	if got := srv.states(); !slices.Equal(got, want) {
		t.Errorf("reports %v, want %v", got, want)
	}
}

// A new binary changed during the drain is not swapped in: the old binary keeps running.
func TestUpdateNewBinaryChangedBeforeSwap(t *testing.T) {
	newRelease(t, "9.9.9")
	srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}}
	b := newUpdateBox(t, "1.0.0", updateBinary, srv)
	b.loop(t)
	srv.wait(t, runnerapi.UpdateDraining)
	if err := <-b.loopDone; err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.dir, "bin/cueflow.new"), []byte("#!/bin/sh\necho 'cueflow 9.9.9'\n# changed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := b.u.finish(); err != nil {
		t.Fatalf("finish: %v", err)
	}
	select {
	case <-b.execs:
		t.Fatal("ran the changed binary")
	default:
	}
	if b.file(t, "bin/cueflow") != "old binary" || b.file(t, "bin/cueflow.new") != "" || b.file(t, "bin/cueflow.prev") != "" {
		t.Errorf("executable %q, .new %q, .prev %q", b.file(t, "bin/cueflow"), b.file(t, "bin/cueflow.new"), b.file(t, "bin/cueflow.prev"))
	}
	want := []string{runnerapi.UpdateDownloading, runnerapi.UpdateDraining, runnerapi.UpdateFailed}
	if got := srv.states(); !slices.Equal(got, want) {
		t.Errorf("reports %v, want %v", got, want)
	}
	if rep := srv.wait(t, runnerapi.UpdateFailed); !strings.Contains(rep.Error, "changed since it was verified") {
		t.Errorf("failed with %q", rep.Error)
	}
	if rec := b.record(t); rec.Phase != "" || !slices.Contains(rec.Failed, "9.9.9 req-1") {
		t.Errorf("update.json: %+v", rec)
	}
}

// A runner whose swap fails after the drain goes back to claiming with the old binary, as `cueflow runner run`
// does (QA #340 D1: it used to exit), and does not act on the same request again.
func TestUpdateSwapFailureKeepsClaiming(t *testing.T) {
	newRelease(t, "9.9.9")
	started, release := fakeJobs(t)
	srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}, jobs: []runnerapi.Job{{ID: "job-a"}}}
	b := newUpdateBox(t, "1.0.0", updateBinary, srv)
	passes := &claimPasses{}
	b.u = newUpdater(b.r, b.args, b.cfgPath, b.exe, passes.stop)
	jobs, cancelJobs := context.WithCancel(context.Background())
	var served error
	done := make(chan struct{})
	go func() { served = serve(b.r, b.u, passes, jobs); close(done) }()
	t.Cleanup(func() {
		passes.stopAll()
		cancelJobs()
		<-done
	})
	<-started
	srv.wait(t, runnerapi.UpdateDraining)
	// Changed while the runner waits for job-a: the check right before the swap refuses it.
	if err := os.WriteFile(filepath.Join(b.dir, "bin/cueflow.new"), []byte("#!/bin/sh\necho 'cueflow 9.9.9'\n# changed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	close(release)
	srv.wait(t, runnerapi.UpdateFailed)
	srv.keepsClaiming(t)
	select {
	case <-done:
		t.Fatalf("the runner stopped after a failed swap: %v", served)
	default:
	}
	srv.mu.Lock()
	srv.offer = [2]string{"9.9.9", "req-1"}
	srv.mu.Unlock()
	srv.keepsClaiming(t)
	time.Sleep(200 * time.Millisecond)
	if got, want := srv.states(), []string{runnerapi.UpdateDownloading, runnerapi.UpdateDraining, runnerapi.UpdateFailed}; !slices.Equal(got, want) {
		t.Errorf("reports %v, want %v", got, want)
	}
	if b.file(t, "bin/cueflow") != "old binary" || b.file(t, "bin/cueflow.new") != "" {
		t.Errorf("executable %q, .new %q", b.file(t, "bin/cueflow"), b.file(t, "bin/cueflow.new"))
	}
}

// A signal while the runner drains for an update drops the update: once the jobs end the runner stops with the
// old binary instead of swapping in the new one, and update.json keeps phase updating for the next start.
func TestUpdateSignalWhileDrainingDropsUpdate(t *testing.T) {
	newRelease(t, "9.9.9")
	started, release := fakeJobs(t)
	srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}, jobs: []runnerapi.Job{{ID: "job-a"}}}
	b := newUpdateBox(t, "1.0.0", updateBinary, srv)
	// Wired as run() does it.
	passes := &claimPasses{}
	b.u = newUpdater(b.r, b.args, b.cfgPath, b.exe, passes.stop)
	jobs, cancelJobs := context.WithCancel(context.Background())
	sigs := make(chan os.Signal, 2)
	signalDone := make(chan struct{})
	go func() {
		drainOnSignal(sigs, time.Hour, passes.stopAll, cancelJobs, slog.New(slog.DiscardHandler))
		close(signalDone)
	}()
	var served error
	done := make(chan struct{})
	go func() { served = serve(b.r, b.u, passes, jobs); close(done) }()
	t.Cleanup(func() {
		close(sigs) // reads as more signals: cancels the jobs and ends drainOnSignal
		<-signalDone
		<-done
	})
	<-started
	srv.wait(t, runnerapi.UpdateDraining)
	sigs <- syscall.SIGTERM
	for !passes.stopped() {
		time.Sleep(time.Millisecond)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the runner did not stop after its jobs ended")
	}
	if served != nil {
		t.Errorf("serve: %v", served)
	}
	select {
	case <-b.execs:
		t.Error("exec'd the new binary after the signal")
	default:
	}
	if got, want := srv.states(), []string{runnerapi.UpdateDownloading, runnerapi.UpdateDraining}; !slices.Equal(got, want) {
		t.Errorf("reports %v, want %v", got, want)
	}
	if got := b.file(t, "bin/cueflow"); got != "old binary" {
		t.Errorf("executable %q", got)
	}
	if rec := b.record(t); rec.Phase != phaseUpdating || rec.RequestID != "req-1" {
		t.Errorf("update.json: %+v", rec)
	}
}

// A runner whose process ended in the middle of an update (its loop ended while draining and finish never ran, as
// after a signal, or it was killed while it downloaded) reports that request failed when it starts again, so that
// the server's state does not stay draining and an admin can ask again (QA #340 D2). The dropped request is not
// tried again; a new one is. The signal side is TestUpdateSignalWhileDrainingDropsUpdate.
func TestUpdateInterruptedReportsFailedOnNextStart(t *testing.T) {
	newRelease(t, "9.9.9")
	srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}}
	b := newUpdateBox(t, "1.0.0", updateBinary, srv)
	b.loop(t)
	srv.wait(t, runnerapi.UpdateDraining)
	if err := <-b.loopDone; err != nil { // told to stop: finish is not called
		t.Fatal(err)
	}
	b.restart()
	if err := b.u.start(); err != nil {
		t.Fatal(err)
	}
	rep := srv.wait(t, runnerapi.UpdateFailed)
	if rep.RequestID != "req-1" || rep.Target != "9.9.9" || !strings.Contains(rep.Error, "stopped before the update finished") {
		t.Errorf("failed report: %+v", rep)
	}
	if b.file(t, "bin/cueflow") != "old binary" || b.file(t, "bin/cueflow.new") != "" {
		t.Errorf("executable %q, .new %q", b.file(t, "bin/cueflow"), b.file(t, "bin/cueflow.new"))
	}
	if rec := b.record(t); rec.Phase != "" || !slices.Contains(rec.Failed, "9.9.9 req-1") {
		t.Errorf("update.json: %+v", rec)
	}
	b.u.offer("9.9.9", "req-1")
	time.Sleep(200 * time.Millisecond)
	if got := srv.states(); len(got) != 3 {
		t.Fatalf("the dropped request was tried again: %v", got)
	}
	b.u.offer("9.9.9", "req-2")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		srv.mu.Lock()
		last := srv.reports[len(srv.reports)-1]
		srv.mu.Unlock()
		if last.RequestID == "req-2" && last.State == runnerapi.UpdateDraining {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a new request is not acted on: %v", srv.states())
		}
	}
}

// A request that comes while another is being handled is not acted on: one download at a time into <exe>.new.
func TestUpdateOneAtATime(t *testing.T) {
	rel := newRelease(t, "9.9.9")
	srv := &updateServer{}
	b := newUpdateBox(t, "1.0.0", updateBinary, srv)
	rel.mu.Lock() // the download waits
	b.u.offer("9.9.9", "req-1")
	b.u.offer("9.9.9", "req-2")
	srv.wait(t, runnerapi.UpdateDownloading)
	rel.mu.Unlock()
	srv.wait(t, runnerapi.UpdateDraining)
	time.Sleep(200 * time.Millisecond)
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, r := range srv.reports {
		if r.RequestID != "req-1" {
			t.Errorf("a second request was acted on: %+v", r)
		}
	}
}

// Anything wrong with the release fails the update before anything is swapped: the old binary keeps running and
// the same request is not tried again, also after a restart.
func TestUpdateFailsSafely(t *testing.T) {
	for _, tc := range []struct {
		name  string
		spoil func(*release)
		err   string
	}{
		{"bad signature", func(r *release) { r.sig = []byte("forged") }, "bad signature"},
		{"bad sha256", func(r *release) { r.binary = []byte("#!/bin/sh\necho 'cueflow 9.9.9'\n# changed\n") }, "sha256"},
		{"not in SHA256SUMS", func(r *release) {
			r.sums = []byte(strings.Repeat("0", 64) + "  cueflow-plan9-mips\n")
			r.sig = testSig(r.sums)
		}, "lists no"},
		{"wrong version", func(r *release) { r.set([]byte("#!/bin/sh\necho 'cueflow 9.9.8'\n")) }, `says "cueflow 9.9.8"`},
		{"does not run", func(r *release) { r.set([]byte("#!/bin/sh\nexit 3\n")) }, "does not run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rel := newRelease(t, "9.9.9")
			rel.mu.Lock()
			tc.spoil(rel)
			rel.mu.Unlock()
			srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}}
			b := newUpdateBox(t, "1.0.0", updateBinary, srv)
			b.loop(t)
			rep := srv.wait(t, runnerapi.UpdateFailed)
			if !strings.Contains(rep.Error, tc.err) {
				t.Errorf("failed with %q, want it to mention %q", rep.Error, tc.err)
			}
			if got := b.file(t, "bin/cueflow"); got != "old binary" {
				t.Errorf("executable %q, want the old binary", got)
			}
			for _, f := range []string{"bin/cueflow.new", "bin/cueflow.prev"} {
				if b.file(t, f) != "" {
					t.Errorf("%s was left", f)
				}
			}
			if !slices.Contains(b.record(t).Failed, "9.9.9 req-1") {
				t.Errorf("update.json does not record the failure: %+v", b.record(t))
			}
			srv.keepsClaiming(t)

			// The loop guard: the same request again, from this process or the next, is not acted on.
			hits := rel.hits.Load()
			b.u.offer("9.9.9", "req-1")
			b.stopClaims()
			<-b.loopDone
			b.restart()
			if err := b.u.start(); err != nil {
				t.Fatal(err)
			}
			b.u.offer("9.9.9", "req-1")
			time.Sleep(200 * time.Millisecond)
			if got := srv.states(); len(got) != 2 || rel.hits.Load() != hits {
				t.Errorf("the failed request was tried again: reports %v", got)
			}
		})
	}
}

// auto_update=false, a target that is not newer and an executable the runner cannot replace refuse the update,
// without downloading anything.
func TestUpdateRefused(t *testing.T) {
	off := false
	for _, tc := range []struct {
		name, version, why string
		setup              func(*testing.T, *updateBox)
	}{
		{"opted out", "1.0.0", "auto_update=false", func(_ *testing.T, b *updateBox) { b.cfg.AutoUpdate = &off }},
		{"same version", "9.9.9", "current", nil},
		{"newer", "10.0.0", "newer", nil},
		{"not writable", "1.0.0", "not_writable", func(t *testing.T, b *updateBox) {
			if os.Geteuid() == 0 {
				t.Skip("root writes anywhere")
			}
			_ = os.Chmod(filepath.Dir(b.exe), 0o555)
			t.Cleanup(func() { _ = os.Chmod(filepath.Dir(b.exe), 0o755) })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rel := newRelease(t, "9.9.9")
			srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}}
			b := newUpdateBox(t, tc.version, updateBinary, srv)
			if tc.setup != nil {
				tc.setup(t, b)
			}
			b.loop(t)
			rep := srv.wait(t, runnerapi.UpdateRefused)
			if !strings.Contains(rep.Error, tc.why) {
				t.Errorf("refused with %q, want %q", rep.Error, tc.why)
			}
			if rel.hits.Load() != 0 || b.file(t, "bin/cueflow") != "old binary" {
				t.Errorf("downloaded %d files; executable %q", rel.hits.Load(), b.file(t, "bin/cueflow"))
			}
		})
	}
}

// A runner in an image says once that it needs the image of the server's version, in one line a host can parse,
// and keeps working; in image-exit mode it then finishes its jobs and exits 75, once per request.
func TestUpdateImage(t *testing.T) {
	line := "cueflow-runner: image update needed target=9.9.9 tag=9.9.9-runner request_id=req-1\n"
	t.Run("image", func(t *testing.T) {
		rel := newRelease(t, "9.9.9")
		srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}}
		b := newUpdateBox(t, "1.0.0", updateImage, srv)
		b.loop(t)
		srv.wait(t, runnerapi.UpdateImageUpdateNeeded)
		srv.keepsClaiming(t)
		if got := b.out.String(); got != line {
			t.Errorf("stdout %q, want %q", got, line)
		}
		if rel.hits.Load() != 0 {
			t.Error("a runner in an image downloaded the binary")
		}
	})
	t.Run("image-exit", func(t *testing.T) {
		started, release := fakeJobs(t)
		srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}, jobs: []runnerapi.Job{{ID: "job-a"}}}
		b := newUpdateBox(t, "1.0.0", updateImageExit, srv)
		b.loop(t)
		<-started
		srv.wait(t, runnerapi.UpdateImageUpdateNeeded)
		select {
		case err := <-b.loopDone:
			t.Fatalf("the loop ended with a job still running: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		close(release)
		if err := <-b.loopDone; err != nil {
			t.Fatal(err)
		}
		err := b.u.finish()
		if ExitCode(err) != ExitImageUpdate {
			t.Fatalf("finish: %v (exit code %d), want exit %d", err, ExitCode(err), ExitImageUpdate)
		}
		if got := b.out.String(); got != line+line {
			t.Errorf("stdout %q, want the line on the request and again before exiting", got)
		}
		// Restarted (on the old image, by restart: unless-stopped), it does not exit again for the same request.
		b.restart()
		if err := b.u.start(); err != nil {
			t.Fatal(err)
		}
		b.u.offer("9.9.9", "req-1")
		time.Sleep(200 * time.Millisecond)
		if got := srv.states(); len(got) != 1 || b.u.exit != nil {
			t.Errorf("acted on the same request again: %v", got)
		}
	})
}

// The documented line: hosts parse it, so its format is fixed.
func TestImageUpdateLine(t *testing.T) {
	got := imageUpdateLine("1.12.0", "0f8c6a1e-3b2d-4c5e-9f00-123456789abc")
	m := regexp.MustCompile(`^cueflow-runner: image update needed target=(\S+) tag=(\S+) request_id=(\S+)$`).FindStringSubmatch(got)
	if m == nil || m[1] != "1.12.0" || m[2] != "1.12.0-runner" || m[3] != "0f8c6a1e-3b2d-4c5e-9f00-123456789abc" {
		t.Fatalf("%q", got)
	}
}

// swapped writes the state a runner leaves just before it re-execs into target.
func (b *updateBox) swapped(t *testing.T, target string, starts int) {
	t.Helper()
	now := time.Now()
	raw, _ := json.Marshal(updateRecord{RequestID: "req-1", Target: target, From: "1.0.0", Phase: phaseSwapped, SwappedAt: &now, Starts: starts})
	if err := os.WriteFile(b.statePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.exe, []byte("new binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.exe+".prev", []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func setConfirmWithin(t *testing.T, d time.Duration) {
	old := confirmWithin
	confirmWithin = d
	t.Cleanup(func() { confirmWithin = old })
}

// A new binary whose claims are answered is kept and reports updated.
func TestUpdateConfirmed(t *testing.T) {
	setConfirmWithin(t, 300*time.Millisecond)
	srv := &updateServer{}
	b := newUpdateBox(t, "9.9.9", updateBinary, srv)
	b.swapped(t, "9.9.9", 0)
	if err := b.u.start(); err != nil {
		t.Fatal(err)
	}
	b.loop(t)
	if rep := srv.wait(t, runnerapi.UpdateUpdated); rep.RequestID != "req-1" || rep.Target != "9.9.9" {
		t.Errorf("report %+v", rep)
	}
	time.Sleep(500 * time.Millisecond)
	select {
	case <-b.execs:
		t.Fatal("a confirmed binary was rolled back")
	default:
	}
	if rec := b.record(t); rec.Phase != "" || b.file(t, "bin/cueflow") != "new binary" {
		t.Errorf("after confirming: %+v, executable %q", rec, b.file(t, "bin/cueflow"))
	}
}

// A new binary that gets no claim answered in time is rolled back: the old binary is restored and run, reports
// rolled_back, and does not take the same request again.
func TestUpdateRolledBackWithoutConfirmation(t *testing.T) {
	setConfirmWithin(t, 100*time.Millisecond)
	srv := &updateServer{failNext: true}
	b := newUpdateBox(t, "9.9.9", updateBinary, srv)
	b.swapped(t, "9.9.9", 0)
	if err := b.u.start(); err != nil {
		t.Fatal(err)
	}
	b.loop(t)
	var c execCall
	select {
	case c = <-b.execs:
	case <-time.After(5 * time.Second):
		t.Fatal("not rolled back")
	}
	if c.path != b.exe || c.exe != "old binary" || c.rec.Phase != phaseRolledBack || !slices.Contains(c.rec.Failed, "9.9.9 req-1") {
		t.Fatalf("at the rollback's exec: %+v", c)
	}
	b.stopClaims()
	<-b.loopDone

	// The old binary starts.
	srv.mu.Lock()
	srv.failNext = false
	srv.mu.Unlock()
	b.cfg.Version = "1.0.0"
	b.restart()
	if err := b.u.start(); err != nil {
		t.Fatal(err)
	}
	if rep := srv.wait(t, runnerapi.UpdateRolledBack); rep.RequestID != "req-1" || !strings.Contains(rep.Error, "no claim answered") {
		t.Errorf("report %+v", rep)
	}
	b.u.offer("9.9.9", "req-1")
	time.Sleep(200 * time.Millisecond)
	if got := srv.states(); len(got) != 1 {
		t.Errorf("the rolled back request was tried again: %v", got)
	}
}

// How an update ended reaches the server even if the server is away for longer than a report is retried: it is
// kept until the server took it, and sent again with the claims and by the next process.
func TestUpdateEndIsReportedOnceTheServerIsBack(t *testing.T) {
	oldRetry := reportRetry
	reportRetry = time.Millisecond
	t.Cleanup(func() { reportRetry = oldRetry })
	for _, c := range []struct {
		name, phase, state string
		restart            bool
	}{
		{"rolled back", phaseRolledBack, runnerapi.UpdateRolledBack, false},
		{"rolled back, restarted", phaseRolledBack, runnerapi.UpdateRolledBack, true},
		{"failed", phaseUpdating, runnerapi.UpdateFailed, false},
		{"failed, restarted", phaseUpdating, runnerapi.UpdateFailed, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := &updateServer{noReport: true}
			b := newUpdateBox(t, "1.0.0", updateBinary, srv)
			raw, _ := json.Marshal(updateRecord{RequestID: "req-1", Target: "9.9.9", From: "1.0.0", Phase: c.phase, Error: "why"})
			if err := os.WriteFile(b.statePath, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := b.u.start(); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the report was not given up on", func() bool {
				b.u.mu.Lock()
				defer b.u.mu.Unlock()
				srv.mu.Lock()
				defer srv.mu.Unlock()
				return srv.refused >= 3 && !b.u.sending
			})
			srv.mu.Lock()
			srv.noReport = false
			srv.mu.Unlock()
			if c.restart {
				b.restart()
				if err := b.u.start(); err != nil {
					t.Fatal(err)
				}
			} else {
				b.loop(t)
			}
			if rep := srv.wait(t, c.state); rep.RequestID != "req-1" || rep.Target != "9.9.9" || rep.Error == "" {
				t.Errorf("report %+v", rep)
			}
			eventually(t, "the sent report is still in update.json", func() bool { return b.record(t).Unsent == nil })
			b.u.confirm() // another answered claim
			time.Sleep(50 * time.Millisecond)
			if got := srv.states(); len(got) != 1 {
				t.Errorf("reports %v, want one", got)
			}
		})
	}
}

// A runner that runs the target after all says nothing: the server marked the update updated from its claims, and
// a late "failed" would replace that for good. Nor does it pass on a state an agent wrote into update.json. On any
// other version the server marks nothing, so the report must end the update.
func TestUpdateEndIsDropped(t *testing.T) {
	setConfirmWithin(t, 50*time.Millisecond)
	unsent := func(state string) *runnerapi.UpdateReport {
		return &runnerapi.UpdateReport{Protocol: runnerapi.ProtocolVersion, RequestID: "req-1", Target: "9.9.9", State: state}
	}
	for _, c := range []struct {
		name, version string
		rec           updateRecord
		want          []string
	}{
		{"updated by hand after a failure", "9.9.9", updateRecord{Unsent: unsent(runnerapi.UpdateFailed)}, nil},
		{"updated by hand after being stopped midway", "9.9.9", updateRecord{Phase: phaseUpdating}, nil},
		{"a newer version by hand", "10.0.0", updateRecord{Phase: phaseUpdating}, []string{runnerapi.UpdateFailed}},
		{"a newer version by hand after the swap", "10.0.0", updateRecord{Phase: phaseSwapped}, []string{runnerapi.UpdateFailed}},
		{"a dev build by hand", "dev", updateRecord{Phase: phaseUpdating}, []string{runnerapi.UpdateFailed}},
		{"no previous binary to roll back to", "9.9.9", updateRecord{Phase: phaseSwapped}, nil},
		{"a forged state", "1.0.0", updateRecord{Unsent: unsent(runnerapi.UpdateRestarting)}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := &updateServer{}
			b := newUpdateBox(t, c.version, updateBinary, srv)
			c.rec.RequestID, c.rec.Target = "req-1", "9.9.9"
			raw, _ := json.Marshal(c.rec)
			if err := os.WriteFile(b.statePath, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := b.u.start(); err != nil {
				t.Fatal(err)
			}
			eventually(t, "update.json still holds an update", func() bool {
				rec := b.record(t)
				return rec.Phase == "" && rec.Unsent == nil
			})
			b.u.confirm() // an answered claim
			time.Sleep(100 * time.Millisecond)
			if got := srv.states(); !slices.Equal(got, c.want) {
				t.Errorf("reports %v, want %v", got, c.want)
			}
		})
	}
}

// eventually waits for ok.
func eventually(t *testing.T, msg string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(msg)
		}
	}
}

// A new binary that keeps dying before it confirms is rolled back on its third start.
func TestUpdateRolledBackOnThirdStart(t *testing.T) {
	srv := &updateServer{}
	b := newUpdateBox(t, "9.9.9", updateBinary, srv)
	b.swapped(t, "9.9.9", 2)
	if _, err := countStart(b.statePath, b.exe, "9.9.9", slog.New(slog.DiscardHandler)); !errors.Is(err, errExecStub) {
		t.Fatalf("countStart: %v, want the rollback's exec", err)
	}
	c := <-b.execs
	if c.exe != "old binary" || c.rec.Phase != phaseRolledBack || !strings.Contains(c.rec.Error, "started 3 times") {
		t.Fatalf("at the rollback's exec: %+v", c)
	}
}

func TestUpdateConfig(t *testing.T) {
	const base = `{"url":"https://x","token":"t"`
	for _, c := range []struct {
		name, body, auto, mode string
		wantAuto               bool
		wantMode               string
	}{
		{"defaults", base + `}`, "", "", true, updateBinary},
		{"opted out in the file", base + `,"auto_update":false}`, "", "", false, updateBinary},
		{"the environment wins", base + `,"auto_update":false}`, "true", "", true, updateBinary},
		{"opted out in the environment", base + `}`, "false", "image", false, updateImage},
		{"image-exit", base + `}`, "", "image-exit", true, updateImageExit},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("CUEFLOW_RUNNER_AUTO_UPDATE", c.auto)
			t.Setenv("CUEFLOW_RUNNER_UPDATE_MODE", c.mode)
			cfg, err := LoadConfig(writeConfig(t, c.body))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.autoUpdate() != c.wantAuto || cfg.updateMode != c.wantMode {
				t.Errorf("auto %v mode %q, want %v %q", cfg.autoUpdate(), cfg.updateMode, c.wantAuto, c.wantMode)
			}
		})
	}
	for _, env := range [][2]string{{"CUEFLOW_RUNNER_AUTO_UPDATE", "sometimes"}, {"CUEFLOW_RUNNER_UPDATE_MODE", "docker"}} {
		t.Run(env[0]+"="+env[1], func(t *testing.T) {
			t.Setenv(env[0], env[1])
			if _, err := LoadConfig(writeConfig(t, base+`}`)); err == nil {
				t.Errorf("%s=%s was accepted", env[0], env[1])
			}
		})
	}
}

func TestSumFor(t *testing.T) {
	sums := []byte("aa  other\n" + strings.Repeat("Ab", 32) + "  cueflow-linux-amd64\n" + strings.Repeat("cd", 32) + " *cueflow-darwin-arm64\n")
	if got, err := sumFor(sums, "cueflow-linux-amd64"); err != nil || got != strings.Repeat("ab", 32) {
		t.Errorf("linux: %q %v", got, err)
	}
	if got, err := sumFor(sums, "cueflow-darwin-arm64"); err != nil || got != strings.Repeat("cd", 32) {
		t.Errorf("binary-mode line: %q %v", got, err)
	}
	if _, err := sumFor(sums, "other"); err == nil {
		t.Error("a short hash was accepted")
	}
	if _, err := sumFor(sums, "cueflow-linux"); err == nil {
		t.Error("a missing file was found")
	}
}

// stubExecutable makes path the runner's executable.
func stubExecutable(t *testing.T, path string) {
	old := executable
	executable = func() (string, error) { return path, nil }
	t.Cleanup(func() { executable = old })
}

// setScript makes script, run as `cueflow version` or `cueflow runner run -check ...`, the release's binary.
func (rel *release) setScript(script string) {
	rel.mu.Lock()
	defer rel.mu.Unlock()
	rel.set([]byte("#!/bin/sh\ncase \"$1\" in\nversion) echo 'cueflow 9.9.9' ;;\n*) " + script + " ;;\nesac\n"))
}

// A new version that cannot start as this runner, here because it rejects runner.json, is never swapped in: the
// update fails with the new binary's error before the drain, and the old binary keeps running.
func TestUpdateCheckFails(t *testing.T) {
	rel := newRelease(t, "9.9.9")
	rel.setScript(`echo 'level=ERROR msg=fatal err="runner.json: unknown field \"x\""' >&2; echo >&2; exit 1`)
	srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}}
	b := newUpdateBox(t, "1.0.0", updateBinary, srv)
	b.loop(t)
	rep := srv.wait(t, runnerapi.UpdateFailed)
	if want := `the new version cannot start as this runner: level=ERROR msg=fatal err="runner.json: unknown field \"x\""`; rep.Error != want {
		t.Errorf("failed with %q, want %q", rep.Error, want)
	}
	if want := []string{runnerapi.UpdateDownloading, runnerapi.UpdateFailed}; !slices.Equal(srv.states(), want) {
		t.Errorf("reports %v, want %v", srv.states(), want)
	}
	if got := b.file(t, "bin/cueflow"); got != "old binary" {
		t.Errorf("executable %q, want the old binary", got)
	}
	if b.file(t, "bin/cueflow.new") != "" {
		t.Error("bin/cueflow.new was left")
	}
	if !slices.Contains(b.record(t).Failed, "9.9.9 req-1") {
		t.Errorf("update.json does not record the failure: %+v", b.record(t))
	}
	srv.keepsClaiming(t)
}

// The check runs the new binary with the runner's own arguments, its whole environment (CUEFLOW_* included) and
// its working directory.
func TestUpdateCheckRunsAsThisRunner(t *testing.T) {
	rel := newRelease(t, "9.9.9")
	out := t.TempDir()
	rel.setScript(`printf '%s\n' "$@" >` + out + `/argv; env >` + out + `/env; pwd >` + out + `/pwd`)
	t.Setenv("CUEFLOW_RUNNER_CONFIG", "/etc/cueflow/runner.json")
	srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}}
	b := newUpdateBox(t, "1.0.0", updateBinary, srv)
	b.args = []string{"--config", b.cfgPath, "-concurrency", "3"}
	b.restart()
	b.loop(t)
	srv.wait(t, runnerapi.UpdateDraining)
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if got, want := read("argv"), "runner\nrun\n-check\n--config\n"+b.cfgPath+"\n-concurrency\n3\n"; got != want {
		t.Errorf("the check ran with\n%s\nwant\n%s", got, want)
	}
	if !slices.Contains(strings.Split(read("env"), "\n"), "CUEFLOW_RUNNER_CONFIG=/etc/cueflow/runner.json") {
		t.Error("the check did not get CUEFLOW_RUNNER_CONFIG")
	}
	if wd, _ := os.Getwd(); strings.TrimSpace(read("pwd")) != wd {
		t.Errorf("the check ran in %q, want %q", read("pwd"), wd)
	}
}

// A version from before -check passes the check: the update goes ahead as it did without one.
func TestUpdateCheckUnknownToTarget(t *testing.T) {
	rel := newRelease(t, "9.9.9")
	rel.setScript(`echo 'flag provided but not defined: -check' >&2; echo 'Usage of run:' >&2; exit 2`)
	srv := &updateServer{offer: [2]string{"9.9.9", "req-1"}}
	b := newUpdateBox(t, "1.0.0", updateBinary, srv)
	b.loop(t)
	srv.wait(t, runnerapi.UpdateDraining)
	if got := b.file(t, "bin/cueflow.new"); got != string(rel.binary) {
		t.Errorf("cueflow.new = %q, want the release's binary", got)
	}
}

// A swapped-in version that cannot read its config (it changed during the drain, or a runner without the check
// updated) is counted before it reads it: its third start puts the previous binary back, and the old binary
// reports rolled_back with the last error.
func TestUpdateRolledBackWhenConfigFails(t *testing.T) {
	srv := &updateServer{}
	b := newUpdateBox(t, "1.0.0", updateBinary, srv)
	b.swapped(t, "9.9.9", 0)
	if err := os.WriteFile(b.cfgPath, []byte(`{"url":"https://x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stubExecutable(t, b.exe)
	var loadErr error
	for start := 1; start <= 2; start++ {
		if loadErr = run([]string{"--config", b.cfgPath}, "9.9.9"); loadErr == nil {
			t.Fatal("the runner started with a bad config")
		}
		if rec := b.record(t); rec.Phase != phaseSwapped || rec.Starts != start || rec.Error != loadErr.Error() {
			t.Fatalf("after start %d: %+v", start, rec)
		}
	}
	select {
	case c := <-b.execs:
		t.Fatalf("rolled back before the third start: %+v", c)
	default:
	}
	_ = run([]string{"--config", b.cfgPath}, "9.9.9")
	c := <-b.execs
	if c.exe != "old binary" || c.rec.Phase != phaseRolledBack ||
		!strings.Contains(c.rec.Error, "started 3 times") || !strings.HasSuffix(c.rec.Error, "; last error: "+loadErr.Error()) {
		t.Fatalf("at the rollback's exec: %+v", c)
	}

	// The old binary starts.
	b.restart()
	if err := b.u.start(); err != nil {
		t.Fatal(err)
	}
	if rep := srv.wait(t, runnerapi.UpdateRolledBack); rep.RequestID != "req-1" || rep.Error != c.rec.Error {
		t.Errorf("report %+v, want the error %q", rep, c.rec.Error)
	}
}

// A start that reads its config clears the error an earlier start left, so the rollback it then gets does not
// blame a config that is fine now. Each start runs in a child process (this test binary again).
func TestUpdateRollbackDropsAnEarlierStartError(t *testing.T) {
	if dir := os.Getenv("CUEFLOW_TEST_START_ERROR_DIR"); dir != "" {
		// CueFlow never answers a claim.
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
		cfg, body := filepath.Join(dir, "runner.json"), `{"url":"`+srv.URL+`","token":"t"}`
		if os.Getenv("CUEFLOW_TEST_START_ERROR_BAD") != "" {
			body = `{"url":"https://x"}`
		}
		if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
			panic(err)
		}
		confirmWithin = 300 * time.Millisecond
		executable = func() (string, error) { return filepath.Join(dir, "bin", "cueflow"), nil }
		execve = func(path string, _ []string) error {
			fmt.Println("exec", path)
			os.Exit(0)
			return nil
		}
		err := Main([]string{"run", "--config", cfg}, "9.9.9")
		fmt.Println("runner returned:", err)
		os.Exit(3)
	}

	b := newUpdateBox(t, "9.9.9", updateBinary, &updateServer{})
	b.swapped(t, "9.9.9", 0)
	start := func(bad bool) (*exec.Cmd, []byte) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestUpdateRollbackDropsAnEarlierStartError$")
		cmd.Env = append(os.Environ(), "CUEFLOW_TEST_START_ERROR_DIR="+b.dir)
		if bad {
			cmd.Env = append(cmd.Env, "CUEFLOW_TEST_START_ERROR_BAD=1")
		}
		out, _ := cmd.CombinedOutput()
		return cmd, out
	}
	cmd, out := start(true)
	if rec := b.record(t); cmd.ProcessState.ExitCode() != 3 || rec.Starts != 1 || !strings.Contains(rec.Error, "missing url or token") {
		t.Fatalf("start 1 with a bad config: %+v\n%s", rec, out)
	}
	cmd, out = start(false)
	rec := b.record(t)
	if cmd.ProcessState.ExitCode() != 0 || !strings.Contains(string(out), "exec "+b.exe) {
		t.Fatalf("start 2 was not rolled back: %+v\n%s", rec, out)
	}
	if rec.Phase != phaseRolledBack || rec.Starts != 2 || rec.Error != "v9.9.9 got no claim answered within 300ms" {
		t.Fatalf("after start 2: %+v", rec)
	}
}

// When the previous binary cannot be put back on the third start, the new version keeps running and the update
// ends failed, not tried again.
func TestUpdateRollbackRestoreFails(t *testing.T) {
	b := newUpdateBox(t, "9.9.9", updateBinary, &updateServer{})
	b.swapped(t, "9.9.9", maxStarts-1)
	if err := os.Remove(b.exe + ".prev"); err != nil {
		t.Fatal(err)
	}
	u, err := countStart(b.statePath, b.exe, "9.9.9", slog.New(slog.DiscardHandler))
	if u != nil || err == nil || !strings.Contains(err.Error(), "restore the previous binary") {
		t.Fatalf("countStart = %v, %v", u, err)
	}
	rec := b.record(t)
	if rec.Phase != "" || !slices.Contains(rec.Failed, "9.9.9 req-1") || rec.Unsent == nil ||
		rec.Unsent.State != runnerapi.UpdateFailed || !strings.Contains(rec.Unsent.Error, "could not be restored") {
		t.Fatalf("after the failed rollback: %+v", rec)
	}
	if b.file(t, "bin/cueflow") != "new binary" {
		t.Fatalf("executable %q", b.file(t, "bin/cueflow"))
	}
}

// A new version that dies after the start is counted but before a claim is answered, on every start, is rolled
// back on its third. The runner runs in a child process (this test binary again), which exits.
func TestUpdateRolledBackAfterEarlyExits(t *testing.T) {
	if dir := os.Getenv("CUEFLOW_TEST_EARLY_EXIT_DIR"); dir != "" {
		// Any request to CueFlow, the first claim included, ends the process.
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { os.Exit(1) }))
		cfg := filepath.Join(dir, "runner.json")
		if err := os.WriteFile(cfg, []byte(`{"url":"`+srv.URL+`","token":"t"}`), 0o600); err != nil {
			panic(err)
		}
		executable = func() (string, error) { return filepath.Join(dir, "bin", "cueflow"), nil }
		execve = func(path string, _ []string) error {
			fmt.Println("exec", path)
			os.Exit(0)
			return nil
		}
		err := Main([]string{"run", "--config", cfg}, "9.9.9")
		fmt.Println("runner returned:", err)
		os.Exit(3)
	}

	b := newUpdateBox(t, "9.9.9", updateBinary, &updateServer{})
	b.swapped(t, "9.9.9", 0)
	for start := 1; start <= 3; start++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestUpdateRolledBackAfterEarlyExits$")
		cmd.Env = append(os.Environ(), "CUEFLOW_TEST_EARLY_EXIT_DIR="+b.dir)
		out, err := cmd.CombinedOutput()
		rec := b.record(t)
		if start < 3 {
			if cmd.ProcessState.ExitCode() != 1 || rec.Phase != phaseSwapped || rec.Starts != start || b.file(t, "bin/cueflow") != "new binary" {
				t.Fatalf("start %d: %v, %+v\n%s", start, err, rec, out)
			}
			continue
		}
		if err != nil || !strings.Contains(string(out), "exec "+b.exe) {
			t.Fatalf("start 3 did not run the previous binary: %v\n%s", err, out)
		}
		if b.file(t, "bin/cueflow") != "old binary" || rec.Phase != phaseRolledBack || !strings.Contains(rec.Error, "started 3 times") {
			t.Fatalf("after start 3: executable %q, %+v", b.file(t, "bin/cueflow"), rec)
		}
	}
}

// runner run -check reads the flags and config and exits: it leaves update.json alone, even one that waits for
// this version, and sends nothing to CueFlow.
func TestRunCheck(t *testing.T) {
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	t.Cleanup(ts.Close)
	b := newUpdateBox(t, "9.9.9", updateBinary, &updateServer{})
	b.swapped(t, "9.9.9", 0)
	stubExecutable(t, b.exe)
	state := b.file(t, "update.json")
	for _, c := range []struct {
		name, cfg string
		ok        bool
	}{
		{"good config", `{"url":"` + ts.URL + `","token":"t"}`, true},
		{"bad config", `{"url":"` + ts.URL + `"}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := os.WriteFile(b.cfgPath, []byte(c.cfg), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := run([]string{"-check", "--config", b.cfgPath}, "9.9.9"); (err == nil) != c.ok {
				t.Errorf("run -check: %v", err)
			}
			if b.file(t, "update.json") != state || b.file(t, "bin/cueflow") != "new binary" {
				t.Errorf("update.json became %s, executable %q", b.file(t, "update.json"), b.file(t, "bin/cueflow"))
			}
			if n := requests.Load(); n != 0 {
				t.Errorf("%d requests to CueFlow", n)
			}
		})
	}
}
