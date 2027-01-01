package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/j75689/cueflow/internal/procenv"
	"github.com/j75689/cueflow/internal/runnerapi"
)

// Update modes (CUEFLOW_RUNNER_UPDATE_MODE). A binary runner replaces its own executable; a runner in an image
// only says that a newer image is needed, since the image is updated as one unit by whatever runs it, and in
// image-exit mode then finishes its jobs and exits with ExitImageUpdate.
const (
	updateBinary    = "binary"
	updateImage     = "image"
	updateImageExit = "image-exit"
)

// ExitImageUpdate is the exit code of a runner in image-exit mode that finished its jobs so that it can be
// recreated from the image of the server's version (EX_TEMPFAIL).
const ExitImageUpdate = 75

// imageUpdateError ends `cueflow runner run` in image-exit mode.
type imageUpdateError struct{ target, id string }

func (e *imageUpdateError) Error() string {
	return fmt.Sprintf("exiting for an update to the %s-runner image", e.target)
}

// ExitCode is the process exit code err from Main asks for, 0 for the usual one.
func ExitCode(err error) int {
	var img *imageUpdateError
	if errors.As(err, &img) {
		return ExitImageUpdate
	}
	return 0
}

// imageUpdateLine is the one stdout line a runner in an image mode prints when it needs a newer image, and again
// right before it exits for it: a host can watch for it and rebuild a derived image from the tag.
func imageUpdateLine(target, id string) string {
	return fmt.Sprintf("cueflow-runner: image update needed target=%s tag=%s-runner request_id=%s", target, target, id)
}

// Phases of update.json.
const (
	phaseUpdating   = "updating"    // downloading or draining: a start that finds it was stopped before the swap
	phaseSwapped    = "swapped"     // the new binary runs and has not confirmed yet
	phaseRolledBack = "rolled_back" // the old binary is back; it reports so
	phaseImageExit  = "image_exit"  // exited once for this request
)

// confirmWithin is how long a new binary has to get a claim answered before it is rolled back; maxStarts is the
// start at which it is rolled back at once (it keeps failing before that).
var (
	confirmWithin = 2 * time.Minute
	maxStarts     = 3
)

// reportRetry is the wait before a report's first retry; tests shorten it.
var reportRetry = 2 * time.Second

// reportTries is how often a report is tried before it is given up on, or left to the next answered claim.
const reportTries = 3

// execve replaces the process, and stdout is where imageUpdateLine goes; tests replace them.
var (
	execve           = procenv.Reexec
	stdout io.Writer = os.Stdout
)

// updateRecord is update.json, next to runner.json: what the runner did about update requests, across the
// restart into the new binary. Agents with allow_shell can edit it, so it only ever stops an update or rolls one
// back: the version comes from the server and the binary from a verified release, never from here.
type updateRecord struct {
	RequestID string     `json:"request_id,omitempty"`
	Target    string     `json:"target,omitempty"`
	From      string     `json:"from,omitempty"`
	Phase     string     `json:"phase,omitempty"`
	SwappedAt *time.Time `json:"swapped_at,omitempty"`
	Starts    int        `json:"starts,omitempty"`
	Error     string     `json:"error,omitempty"`
	// Failed lists the "<target> <request id>" pairs that failed: they are never tried again, only a new request is.
	Failed []string `json:"failed,omitempty"`
	// Unsent is how an update ended, until the server has been told (see flush).
	Unsent *runnerapi.UpdateReport `json:"unsent,omitempty"`
}

// maxFailed is how many failed requests update.json remembers.
const maxFailed = 20

// updater carries out the server's update requests for a runner.
type updater struct {
	r          *Runner
	log        *slog.Logger
	mode       string
	args       []string // the arguments of `runner run`
	exe        string   // the executable, symlinks resolved
	statePath  string   // update.json
	sigstore   string   // Sigstore trust root cache
	stopClaims func()

	mu      sync.Mutex
	rec     updateRecord
	handled map[string]bool // request ids seen by this process
	timer   *time.Timer     // rolls back an unconfirmed swap
	busy    bool            // a request is being handled: others wait until it is done
	swap    *updateRecord   // set when the new binary is ready and the runner drains for it
	sum     string          // the signed sha256 of the new binary, checked again right before the swap
	exit    *imageUpdateError
	sending bool // flush is sending rec.Unsent
}

// newUpdater sets up updates for r, started with the arguments args of `runner run`, whose config was read from
// cfgPath and whose executable is exe; stopClaims makes r's Loop drain and return.
func newUpdater(r *Runner, args []string, cfgPath, exe string, stopClaims func()) *updater {
	dir := filepath.Dir(cfgPath)
	u := &updater{r: r, log: r.log, mode: r.cfg.updateMode, args: args, exe: exe, statePath: statePath(cfgPath),
		sigstore: filepath.Join(dir, "sigstore"), stopClaims: stopClaims, handled: map[string]bool{}}
	r.upd = u
	return u
}

// statePath is update.json, next to the config at cfgPath.
func statePath(cfgPath string) string {
	return filepath.Join(filepath.Dir(cfgPath), "update.json")
}

// executable is the running binary's path, symlinks resolved: the file an update replaces. Tests replace it.
var executable = func() (string, error) {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return "", fmt.Errorf("find the runner's executable: %w", err)
	}
	return exe, nil
}

func (u *updater) load() {
	raw, err := os.ReadFile(u.statePath)
	if err == nil {
		err = json.Unmarshal(raw, &u.rec)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		u.log.Warn("update state unreadable; starting afresh", "path", u.statePath, "err", err)
		u.rec = updateRecord{}
	}
}

// save writes u.rec; the caller holds u.mu.
func (u *updater) save() {
	raw, _ := json.MarshalIndent(u.rec, "", "  ")
	tmp := u.statePath + ".tmp"
	err := os.WriteFile(tmp, raw, 0o600)
	if err == nil {
		err = os.Rename(tmp, u.statePath)
	}
	if err != nil {
		u.log.Warn("could not save the update state", "path", u.statePath, "err", err)
	}
}

func (u *updater) failed(target, id string) bool {
	for _, f := range u.rec.Failed {
		if f == target+" "+id {
			return true
		}
	}
	return false
}

// markFailed records that the request failed; the caller holds u.mu.
func (u *updater) markFailed(target, id string) {
	if !u.failed(target, id) {
		u.rec.Failed = append(u.rec.Failed, target+" "+id)
		u.rec.Failed = u.rec.Failed[max(0, len(u.rec.Failed)-maxFailed):]
	}
	u.save()
}

// ended records that request id ended in state without the update, for flush to tell the server; the caller holds
// u.mu, saves u.rec and calls flush.
func (u *updater) ended(id, target, state, msg string) {
	u.rec.Unsent = &runnerapi.UpdateReport{Protocol: runnerapi.ProtocolVersion, RequestID: id, Target: target, State: state, Error: msg}
}

// flush sends the report ended recorded, if there is one, and keeps it in update.json until the server took it:
// each start and each answered claim tries again. Without it the server would show the update as running for good,
// and offer no other: the server being away is a common reason for a rollback. The caller must not hold u.mu.
//
// A runner that runs the target after all (updated by hand, or the previous binary could not be restored) drops
// the report: the server sees that version in its claims and marks the update updated, which must stand. So does
// one whose update.json, which agents may edit, names a state that ended never records.
func (u *updater) flush(tries int) {
	u.mu.Lock()
	rep := u.rec.Unsent
	if rep == nil || u.sending {
		u.mu.Unlock()
		return
	}
	if u.r.cfg.Version == rep.Target || // as the server compares them: any other version, newer too, must report
		(rep.State != runnerapi.UpdateFailed && rep.State != runnerapi.UpdateRolledBack) {
		u.rec.Unsent = nil
		u.save()
		u.mu.Unlock()
		return
	}
	u.sending = true
	u.mu.Unlock()
	sent := u.send(*rep, tries)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.sending = false
	if sent && u.rec.Unsent == rep { // not one recorded meanwhile
		u.rec.Unsent = nil
		u.save()
	}
}

// report tells the server how request id is going; it is retried a little, and otherwise only logged.
func (u *updater) report(id, target, state, msg string) {
	u.send(runnerapi.UpdateReport{Protocol: runnerapi.ProtocolVersion, RequestID: id, Target: target, State: state, Error: msg}, reportTries)
}

// send sends rep, trying up to tries times; it reports whether the server took it.
func (u *updater) send(rep runnerapi.UpdateReport, tries int) bool {
	for attempt := 0; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := u.r.cfg.post(ctx, "/update", rep, nil, true)
		cancel()
		if err == nil {
			return true
		}
		if attempt+1 >= tries || revoked(err) {
			u.r.log.Warn("could not report the update state", "state", rep.State, "err", err)
			return false
		}
		time.Sleep(time.Duration(attempt+1) * reportRetry)
	}
}

// countStart runs when `runner run` starts, before it reads its config: a new binary that has not confirmed yet
// counts this start, and is rolled back at once on its maxStarts-th, also when it keeps failing before it gets
// as far as its config. It returns the updater to keep this start's error with (keepStartError), nil if no update
// waits for this version; and an error only if a rollback failed.
func countStart(statePath, exe, version string, log *slog.Logger) (*updater, error) {
	u := &updater{log: log, exe: exe, statePath: statePath}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.load()
	if u.rec.Phase != phaseSwapped || runnerapi.CompareVersion(version, u.rec.Target) != runnerapi.VersionCurrent {
		return nil, nil // start deals with it
	}
	u.rec.Starts++
	u.save()
	if u.rec.Starts >= maxStarts {
		return nil, u.rollback(fmt.Sprintf("v%s started %d times without getting a claim answered", u.rec.Target, u.rec.Starts))
	}
	return u, nil
}

// keepStartError records err, which ended this start of the new binary, for the rollback to report; nil (this
// start read its config) clears an earlier start's error, which no longer applies.
func (u *updater) keepStartError(err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rec.Error = ""
	if err != nil {
		u.rec.Error = err.Error()
	}
	u.save()
}

// start runs before the loop, after countStart. A new binary that has not confirmed yet has confirmWithin to
// confirm. An old binary that is back reports so, and one stopped in the middle of an update reports that update
// failed, so that an admin can ask again.
func (u *updater) start() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.load()
	if u.rec.Unsent != nil {
		go u.flush(reportTries)
	}
	switch u.rec.Phase {
	case phaseUpdating:
		u.abandon("the runner stopped before the update finished")
	case phaseSwapped:
		if runnerapi.CompareVersion(u.r.cfg.Version, u.rec.Target) != runnerapi.VersionCurrent {
			// Not the binary the update put there: it stopped before the swap, or someone replaced it since.
			u.abandon(fmt.Sprintf("the update did not take: this runner runs %q", u.r.cfg.Version))
			return nil
		}
		u.r.log.Info("running the updated version; it is kept once the server answers a claim", "version", u.r.cfg.Version, "within", confirmWithin)
		u.timer = time.AfterFunc(confirmWithin, func() {
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.rec.Phase == phaseSwapped {
				if err := u.rollback(fmt.Sprintf("v%s got no claim answered within %s", u.rec.Target, confirmWithin)); err != nil {
					u.r.log.Error("could not roll back", "err", err)
					go u.flush(reportTries)
				}
			}
		})
	case phaseRolledBack:
		rec := u.rec
		u.rec.Phase, u.rec.Error = "", ""
		u.ended(rec.RequestID, rec.Target, runnerapi.UpdateRolledBack, rec.Error)
		u.save()
		u.r.log.Warn("rolled back an update that did not work", "target", rec.Target, "reason", rec.Error)
		go u.flush(reportTries)
	}
	return nil
}

// abandon gives up on the update in update.json, which this process will not finish: this version keeps
// running, and the request is reported failed and not tried again. The caller holds u.mu.
func (u *updater) abandon(reason string) {
	rec := u.rec
	u.r.log.Warn("dropping an unfinished update; this version keeps running", "target", rec.Target, "reason", reason)
	_ = os.Remove(u.exe + ".new")
	u.rec.Phase = ""
	u.ended(rec.RequestID, rec.Target, runnerapi.UpdateFailed, reason)
	u.markFailed(rec.Target, rec.RequestID)
	go u.flush(reportTries)
}

// rollback puts the previous binary back and runs it; it returns only if that failed, and then records the
// failure in Unsent without sending it: flush drops it, since this process runs the target. The caller holds u.mu.
func (u *updater) rollback(reason string) error {
	if u.rec.Error != "" {
		reason += "; last error: " + u.rec.Error
	}
	u.log.Error("rolling back the update", "target", u.rec.Target, "reason", reason)
	if err := os.Rename(u.exe+".prev", u.exe); err != nil {
		u.rec.Phase = ""
		u.ended(u.rec.RequestID, u.rec.Target, runnerapi.UpdateFailed, reason+"; and the previous binary could not be restored: "+err.Error())
		u.markFailed(u.rec.Target, u.rec.RequestID)
		return fmt.Errorf("restore the previous binary: %w", err)
	}
	u.rec.Phase, u.rec.Error = phaseRolledBack, reason
	u.markFailed(u.rec.Target, u.rec.RequestID)
	return execve(u.exe, os.Args)
}

// confirm is told that the server answered a claim: a new binary waiting for that is kept, and a report the
// server has not got yet is sent again.
func (u *updater) confirm() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.rec.Unsent != nil {
		go u.flush(1) // the next claim is the retry
	}
	if u.rec.Phase != phaseSwapped {
		return
	}
	if u.timer != nil {
		u.timer.Stop()
	}
	rec := u.rec
	u.rec.Phase, u.rec.Starts = "", 0
	u.save()
	u.r.log.Info("updated", "from", rec.From, "to", rec.Target)
	go u.report(rec.RequestID, rec.Target, runnerapi.UpdateUpdated, "")
}

// offer is told that the server asks for an update to target (request id). Each request is acted on once.
func (u *updater) offer(target, id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if id == "" || u.handled[id] || u.rec.RequestID == id || u.failed(target, id) || u.busy || u.swap != nil || u.exit != nil {
		return
	}
	u.handled[id] = true
	u.busy = true
	go u.handle(target, id)
}

// handle carries out request id for target.
func (u *updater) handle(target, id string) {
	defer func() {
		u.mu.Lock()
		u.busy = false
		u.mu.Unlock()
	}()
	cfg := u.r.cfg
	refuse := func(why string) {
		u.r.log.Warn("refusing the update the server asks for", "target", target, "reason", why)
		u.report(id, target, runnerapi.UpdateRefused, why)
	}
	if st := runnerapi.CompareVersion(cfg.Version, target); st != runnerapi.VersionOutdated {
		refuse(fmt.Sprintf("this runner runs %q, which is %s next to %s", cfg.Version, st, target))
		return
	}
	if !cfg.autoUpdate() {
		refuse("auto_update=false")
		return
	}
	if u.mode == updateImage || u.mode == updateImageExit {
		fmt.Fprintln(stdout, imageUpdateLine(target, id))
		u.r.log.Warn("the server runs a newer version: recreate this runner from the newer image", "tag", target+"-runner")
		u.report(id, target, runnerapi.UpdateImageUpdateNeeded, "")
		if u.mode == updateImageExit {
			u.mu.Lock()
			u.rec.RequestID, u.rec.Target, u.rec.From, u.rec.Phase = id, target, cfg.Version, phaseImageExit
			u.save()
			u.exit = &imageUpdateError{target: target, id: id}
			u.mu.Unlock()
			u.r.log.Info("finishing running jobs, then exiting for the newer image", "code", ExitImageUpdate)
			u.stopClaims()
		}
		return
	}
	if err := writable(filepath.Dir(u.exe)); err != nil {
		refuse("not_writable: " + err.Error())
		return
	}
	fail := func(err error) {
		u.r.log.Error("update failed; this version keeps running", "target", target, "err", err)
		u.mu.Lock()
		u.rec.Phase = ""
		u.ended(id, target, runnerapi.UpdateFailed, err.Error())
		u.markFailed(target, id)
		u.mu.Unlock()
		u.flush(reportTries)
	}
	u.r.log.Info("updating to the server's version", "target", target)
	u.mu.Lock()
	u.rec.RequestID, u.rec.Target, u.rec.From, u.rec.Phase = id, target, cfg.Version, phaseUpdating
	u.save()
	u.mu.Unlock()
	u.report(id, target, runnerapi.UpdateDownloading, "")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	next := u.exe + ".new"
	sum, err := downloadRelease(ctx, target, next, u.sigstore)
	if err != nil {
		fail(err)
		return
	}
	if err := smokeTest(ctx, next, target); err != nil {
		os.Remove(next)
		fail(err)
		return
	}
	if err := u.checkRun(ctx, next, target); err != nil {
		os.Remove(next)
		fail(err)
		return
	}
	u.report(id, target, runnerapi.UpdateDraining, "")
	u.mu.Lock()
	u.swap, u.sum = &updateRecord{RequestID: id, Target: target, From: cfg.Version}, sum
	u.mu.Unlock()
	u.r.log.Info("verified the new version; finishing running jobs before restarting into it", "target", target)
	u.stopClaims()
}

// finish runs once the loop has drained for an update: in image-exit mode it returns the error that exits with
// ExitImageUpdate; for a binary it swaps in the new one and runs it. If that fails, the update is reported failed
// and finish returns nil: this version keeps running and claims again.
func (u *updater) finish() error {
	defer u.flush(reportTries) // once u.mu is free
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.exit != nil {
		fmt.Fprintln(stdout, imageUpdateLine(u.exit.target, u.exit.id))
		return u.exit
	}
	if u.swap == nil {
		return nil
	}
	s := u.swap
	// The new binary sat in a directory the runner's user can write to for the whole drain: what is run must
	// still be what was verified.
	err := checkSum(u.exe+".new", u.sum)
	if err == nil {
		u.report(s.RequestID, s.Target, runnerapi.UpdateRestarting, "")
		now := time.Now().UTC()
		u.rec.RequestID, u.rec.Target, u.rec.From, u.rec.Phase, u.rec.SwappedAt, u.rec.Starts, u.rec.Error =
			s.RequestID, s.Target, s.From, phaseSwapped, &now, 0, ""
		u.save()
		// Link, then rename over: the executable is always either the old binary or the new one, even if the
		// process dies in between.
		_ = os.Remove(u.exe + ".prev")
		if err = os.Link(u.exe, u.exe+".prev"); err == nil {
			err = os.Rename(u.exe+".new", u.exe)
		}
	}
	if err == nil {
		u.r.log.Info("restarting into the new version", "target", s.Target)
		err = execve(u.exe, os.Args)
		_ = os.Rename(u.exe+".prev", u.exe) // still here: put the old binary back
	}
	_ = os.Remove(u.exe + ".new")
	u.r.log.Error("could not swap in the new binary; this version keeps running", "target", s.Target, "err", err)
	u.swap, u.sum = nil, ""
	u.rec.Phase = ""
	u.ended(s.RequestID, s.Target, runnerapi.UpdateFailed, "swap in the new binary: "+err.Error())
	u.markFailed(s.Target, s.RequestID)
	return nil
}

// claimPasses gives each pass of the runner's loop its own claims context: stop ends the current pass (an update
// drains it), stopAll ends it and every pass after it (the runner was told to stop).
type claimPasses struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	all    bool
}

// next starts a pass; false once stopAll was called.
func (p *claimPasses) next() (context.Context, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.all {
		return nil, false
	}
	var ctx context.Context
	ctx, p.cancel = context.WithCancel(context.Background())
	return ctx, true
}

func (p *claimPasses) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != nil {
		p.cancel()
	}
}

func (p *claimPasses) stopAll() {
	p.mu.Lock()
	p.all = true
	p.mu.Unlock()
	p.stop()
}

func (p *claimPasses) stopped() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.all
}

// serve runs r's loop until the runner is told to stop or an update ends it. After a drain for an update, finish
// carries it out; if this version is still running then, the loop claims again. An update drained for when the
// runner is told to stop is dropped: the next start reports it failed.
func serve(r *Runner, u *updater, passes *claimPasses, jobs context.Context) error {
	for {
		claims, ok := passes.next()
		if !ok {
			return nil
		}
		if err := r.Loop(claims, jobs); err != nil {
			return err
		}
		if passes.stopped() {
			return nil
		}
		if err := u.finish(); err != nil {
			return err
		}
	}
}

// smokeTest checks that the binary at path runs and is version v.
func smokeTest(ctx context.Context, path, v string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := procenv.CommandContext(ctx, path, []string{"version"}).Output()
	if err != nil {
		return fmt.Errorf("the new binary does not run: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != "cueflow "+v {
		return fmt.Errorf("the new binary says %q, want %q", got, "cueflow "+v)
	}
	return nil
}

// checkRun runs the new binary at path as this runner: `runner run -check` with this process's arguments,
// environment and working directory reads the runner's flags and config and exits. A version without -check
// passes: smokeTest ran it already.
func (u *updater) checkRun(ctx context.Context, path, target string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	cmd := procenv.SelfCommandContext(ctx, path, append([]string{"runner", "run", "-check"}, u.args...))
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if strings.Contains(stderr.String(), "flag provided but not defined: -check") {
		u.r.log.Warn("the new version cannot check this runner's config before the swap; updating without", "target", target)
		return nil
	}
	why := err.Error()
	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		why = strings.ToValidUTF8(last[:min(len(last), 300)], "")
	}
	return fmt.Errorf("the new version cannot start as this runner: %s", why)
}

// writable reports whether files can be created in dir.
func writable(dir string) error {
	f, err := os.CreateTemp(dir, ".cueflow-update-check-*")
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}
