package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/domain"
	"github.com/j75689/cueflow/internal/runnerapi"
	"github.com/j75689/cueflow/internal/store"
	"github.com/j75689/cueflow/internal/version"
)

// --- admin side (/api/v1) ---

func (s *Server) listRunners(w http.ResponseWriter, r *http.Request) {
	runners, err := s.Store.ListRunners(r.Context())
	if err != nil {
		s.Fail(w, err)
		return
	}
	views := make([]runnerView, len(runners))
	for i, rn := range runners {
		views[i] = viewRunner(rn)
	}
	WriteJSON(w, http.StatusOK, views)
}

// runnerView is a runner as the admin API shows it: with how its version compares with this server's, worked
// out on every answer so it follows a server upgrade without touching what is stored.
type runnerView struct {
	*store.Runner
	ExpectedVersion string                  `json:"expected_version"`
	Outdated        bool                    `json:"outdated"`
	VersionStatus   runnerapi.VersionStatus `json:"version_status"`
}

func viewRunner(r *store.Runner) runnerView {
	st := runnerapi.CompareVersion(r.Version, version.Version)
	return runnerView{Runner: r, ExpectedVersion: version.Version, Outdated: st == runnerapi.VersionOutdated, VersionStatus: st}
}

type registrationBody struct {
	Labels []string    `json:"labels"`
	OrgIDs []uuid.UUID `json:"org_ids"`
	// TTLMinutes is how long the token can still be used; default 60, at most 24 hours.
	TTLMinutes int `json:"ttl_minutes"`
	// Priority is the new runner's priority (store.MinRunnerPriority..MaxRunnerPriority); default 0.
	Priority int `json:"priority"`
}

func (s *Server) createRegistration(w http.ResponseWriter, r *http.Request) {
	var body registrationBody
	if err := Decode(r, &body); err != nil {
		s.Fail(w, err)
		return
	}
	ttl := body.TTLMinutes
	if ttl <= 0 {
		ttl = 60
	}
	if ttl > 24*60 {
		ttl = 24 * 60
	}
	token, exp, err := s.Store.CreateRegistration(r.Context(), body.Labels, body.OrgIDs, body.Priority, time.Duration(ttl)*time.Minute)
	if err != nil {
		s.Fail(w, err)
		return
	}
	url := strings.TrimRight(s.machineURL(), "/")
	WriteJSON(w, http.StatusCreated, map[string]any{
		"token": token, "expires_at": exp, "url": url,
		"command": fmt.Sprintf("cueflow runner register --url %s --token %s --name <name>", url, token),
	})
}

// runnerBody leaves out max_concurrency: the runner reports its own with every claim.
type runnerBody struct {
	Name     *string      `json:"name"`
	Labels   *[]string    `json:"labels"`
	OrgIDs   *[]uuid.UUID `json:"org_ids"`
	IsActive *bool        `json:"is_active"`
	Priority *int         `json:"priority"`
}

func (s *Server) updateRunner(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	var body runnerBody
	if err := Decode(r, &body); err != nil {
		s.Fail(w, err)
		return
	}
	out, err := s.Store.UpdateRunner(r.Context(), id, store.RunnerPatch{Name: body.Name, Labels: body.Labels,
		OrgIDs: body.OrgIDs, IsActive: body.IsActive, Priority: body.Priority})
	if err != nil {
		s.Fail(w, err)
		return
	}
	s.Broker.PublishGlobal("runner.updated", map[string]any{"id": out.ID})
	WriteJSON(w, http.StatusOK, viewRunner(out))
}

func (s *Server) deleteRunner(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	if err := s.Store.DeleteRunner(r.Context(), id); err != nil {
		s.Fail(w, err)
		return
	}
	s.Broker.PublishGlobal("runner.updated", map[string]any{"id": id})
	w.WriteHeader(http.StatusNoContent)
}

// requestRunnerUpdate asks an outdated runner to update itself to this server's version: its next claim answer
// says so. Only the admin (the dashboard) can: runner and agent tokens do not pass s.auth. A runner can only be
// moved forward, to the version this server runs, and the runner itself still verifies the release and may refuse.
func (s *Server) requestRunnerUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	rn, err := s.Store.GetRunner(r.Context(), id)
	if err != nil {
		s.Fail(w, err)
		return
	}
	if st := runnerapi.CompareVersion(rn.Version, version.Version); st != runnerapi.VersionOutdated {
		WriteError(w, http.StatusConflict, "not_outdated",
			fmt.Sprintf("runner %q runs version %q, which is %s next to this server's %s: only an older runner can be updated", rn.Name, rn.Version, st, version.Version))
		return
	}
	out, err := s.Store.RequestRunnerUpdate(r.Context(), id, version.Version)
	if err != nil {
		s.Fail(w, err)
		return
	}
	s.Broker.PublishGlobal("runner.updated", map[string]any{"id": out.ID})
	WriteJSON(w, http.StatusAccepted, viewRunner(out))
}

func (s *Server) taskRunnerJobs(w http.ResponseWriter, r *http.Request) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return
	}
	jobs, err := s.Store.ListTaskRunnerJobs(r.Context(), id)
	if err != nil {
		s.Fail(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, jobs)
}

// --- runner side (/api/runner/v1) ---

type runnerCtxKey struct{}

func (s *Server) runnerRoutes(r chi.Router) {
	r.Use(s.requestLog)
	r.Post("/register", s.runnerRegister)
	r.Group(func(r chi.Router) {
		r.Use(s.runnerAuth)
		r.Post("/jobs/claim", s.runnerClaim)
		r.Post("/jobs/{id}/events", s.runnerEvents)
		r.Post("/jobs/{id}/heartbeat", s.runnerHeartbeat)
		r.Post("/jobs/{id}/complete", s.runnerComplete)
		r.Post("/update", s.runnerUpdate)
	})
}

func (s *Server) runnerAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		runner, err := s.Store.RunnerByToken(r.Context(), tok)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			// Not a 401: a runner takes that as revoked and stops its agents. The caller is not known, so it
			// isn't told the error.
			s.Logger.Error("look up a runner's token", "err", err)
			WriteError(w, http.StatusServiceUnavailable, "unavailable", "could not check the runner token; try again")
			return
		}
		if err != nil {
			WriteError(w, http.StatusUnauthorized, runnerapi.CodeRunnerRevoked, "missing, invalid or revoked runner token")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), runnerCtxKey{}, runner)))
	})
}

func runnerFrom(r *http.Request) *store.Runner {
	return r.Context().Value(runnerCtxKey{}).(*store.Runner)
}

func protocolOK(w http.ResponseWriter, v int) bool {
	if v != runnerapi.ProtocolVersion {
		WriteError(w, http.StatusUpgradeRequired, "upgrade_required",
			fmt.Sprintf("this server speaks runner protocol %d; update the runner", runnerapi.ProtocolVersion))
		return false
	}
	return true
}

// expectVersion tells the runner which version this server expects, on the answers that accept it (not on a
// 426 or 401), so an outdated runner can say so in its log.
func expectVersion(w http.ResponseWriter) {
	w.Header().Set(runnerapi.ExpectedVersionHeader, version.Version)
}

// offerUpdate asks the runner to update itself to this server's version while an admin's request for it is
// pending and it is still older.
func offerUpdate(w http.ResponseWriter, rn *store.Runner) {
	if rn.UpdateState == runnerapi.UpdatePending && runnerapi.CompareVersion(rn.Version, version.Version) == runnerapi.VersionOutdated {
		w.Header().Set(runnerapi.UpdateHeader, version.Version)
		w.Header().Set(runnerapi.UpdateIDHeader, rn.UpdateRequestID)
	}
}

func (s *Server) runnerRegister(w http.ResponseWriter, r *http.Request) {
	var req runnerapi.RegisterRequest
	if err := Decode(r, &req); err != nil {
		s.Fail(w, err)
		return
	}
	if !protocolOK(w, req.Protocol) {
		return
	}
	runner, token, err := s.Store.RegisterRunner(r.Context(), req.Token, req.Name, req.Version, req.Platform, req.Labels, req.Concurrency)
	if errors.Is(err, domain.ErrNotFound) {
		WriteError(w, http.StatusUnauthorized, "invalid_registration", "the registration token is invalid, used or expired")
		return
	}
	if err != nil {
		s.Fail(w, err)
		return
	}
	s.Broker.PublishGlobal("runner.updated", map[string]any{"id": runner.ID})
	expectVersion(w)
	WriteJSON(w, http.StatusCreated, runnerapi.RegisterResponse{RunnerID: runner.ID.String(), Token: token,
		Name: runner.Name, Labels: runner.Labels})
}

// runnerClaim answers with a job as soon as one is available, or 204: at once when the runner asks with
// wait 0 (it polls), after up to ClaimWait otherwise (a long poll).
func (s *Server) runnerClaim(w http.ResponseWriter, r *http.Request) {
	var req runnerapi.ClaimRequest
	if err := Decode(r, &req); err != nil {
		s.Fail(w, err)
		return
	}
	if !protocolOK(w, req.Protocol) {
		return
	}
	runner, changed, err := s.Store.ReportRunner(r.Context(), runnerFrom(r), req.Version, req.Concurrency)
	if err != nil {
		s.Fail(w, err)
		return
	}
	if changed {
		s.Broker.PublishGlobal("runner.updated", map[string]any{"id": runner.ID})
	}
	wait := runnerapi.ClaimWait
	if req.Wait != nil {
		wait = max(0, min(*req.Wait, runnerapi.ClaimWait))
	}
	deadline := time.NewTimer(time.Duration(wait) * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		job, err := s.Store.ClaimRunnerJob(r.Context(), runner)
		if err != nil {
			s.Fail(w, err)
			return
		}
		if job != nil {
			var out runnerapi.Job
			if err := json.Unmarshal(job.Payload, &out); err != nil {
				_, _ = s.Store.EndRunnerJob(r.Context(), job.ID, store.JobFailed, map[string]any{"error": "bad job payload"})
				s.Fail(w, err)
				return
			}
			out.ID = job.ID.String()
			s.Crew.RunnerPickedUp(r.Context(), job.TaskID, runner.Name)
			s.Broker.Publish(s.Store.TaskOrg(r.Context(), job.TaskID), "task.updated", map[string]any{"id": job.TaskID})
			expectVersion(w)
			offerUpdate(w, runner)
			WriteJSON(w, http.StatusOK, out)
			return
		}
		if wait == 0 {
			expectVersion(w)
			offerUpdate(w, runner)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			expectVersion(w)
			offerUpdate(w, runner)
			w.WriteHeader(http.StatusNoContent)
			return
		case <-tick.C:
		}
		// Revoking or disabling a runner takes effect even mid-poll.
		cur, err := s.Store.GetRunner(r.Context(), runner.ID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			s.Fail(w, err)
			return
		}
		if err != nil || !cur.IsActive {
			WriteError(w, http.StatusUnauthorized, runnerapi.CodeRunnerRevoked, "this runner was revoked or disabled")
			return
		}
		runner = cur
	}
}

// ownedJob loads the job a runner is talking about; a job it does not own looks like it does not exist.
func (s *Server) ownedJob(w http.ResponseWriter, r *http.Request) (*store.RunnerJob, *store.Runner, bool) {
	id, err := PathID(r)
	if err != nil {
		s.Fail(w, err)
		return nil, nil, false
	}
	runner := runnerFrom(r)
	job, err := s.Store.GetRunnerJob(r.Context(), id)
	if err != nil || job.RunnerID == nil || *job.RunnerID != runner.ID {
		WriteError(w, http.StatusNotFound, "not_found", "no such job")
		return nil, nil, false
	}
	return job, runner, true
}

func (s *Server) runnerEvents(w http.ResponseWriter, r *http.Request) {
	job, runner, ok := s.ownedJob(w, r)
	if !ok {
		return
	}
	var req runnerapi.EventsRequest
	if err := Decode(r, &req); err != nil {
		s.Fail(w, err)
		return
	}
	if len(req.Events) > 200 {
		req.Events = req.Events[:200]
	}
	lost := s.Crew.RunnerJobLost(r.Context(), job)
	if !lost && (job.Status == store.JobRunning || job.Status == store.JobCanceling) {
		s.Crew.ApplyRunnerEvents(r.Context(), job, req.Events)
	}
	status, err := s.Store.HeartbeatRunnerJob(r.Context(), job.ID, runner.ID)
	if err != nil {
		s.Fail(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, runnerapi.JobStatus{Cancel: lost || status != store.JobRunning})
}

func (s *Server) runnerHeartbeat(w http.ResponseWriter, r *http.Request) {
	job, runner, ok := s.ownedJob(w, r)
	if !ok {
		return
	}
	// A quiet runner is stopped too; one already told to stop needs no check.
	lost := job.Status == store.JobRunning && s.Crew.RunnerJobLost(r.Context(), job)
	status, err := s.Store.HeartbeatRunnerJob(r.Context(), job.ID, runner.ID)
	if err != nil {
		s.Fail(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, runnerapi.JobStatus{Cancel: lost || status != store.JobRunning})
}

func (s *Server) runnerComplete(w http.ResponseWriter, r *http.Request) {
	job, runner, ok := s.ownedJob(w, r)
	if !ok {
		return
	}
	var req runnerapi.CompleteRequest
	if err := Decode(r, &req); err != nil {
		s.Fail(w, err)
		return
	}
	status := store.JobDone
	switch {
	case req.Canceled:
		status = store.JobCanceled
	case req.Error != "" || req.TimedOut:
		status = store.JobFailed
	}
	changed, err := s.Store.CompleteRunnerJob(r.Context(), job.ID, runner.ID, status, req)
	if err != nil {
		s.Fail(w, err)
		return
	}
	// A job already closed by the server (canceled, expired) is not an error for the runner.
	WriteJSON(w, http.StatusOK, map[string]any{"accepted": changed})
}

// maxUpdateError is the most of a runner's update error that is kept.
const maxUpdateError = 500

// runnerUpdate records how the runner's update is going. A report for another request than its latest (one an
// admin has since replaced) is accepted and ignored.
func (s *Server) runnerUpdate(w http.ResponseWriter, r *http.Request) {
	var req runnerapi.UpdateReport
	if err := Decode(r, &req); err != nil {
		s.Fail(w, err)
		return
	}
	if !protocolOK(w, req.Protocol) {
		return
	}
	if !runnerapi.ReportableUpdateState(req.State) {
		WriteError(w, http.StatusBadRequest, "invalid_state", fmt.Sprintf("a runner cannot report the update state %q", req.State))
		return
	}
	msg := req.Error
	if len(msg) > maxUpdateError {
		msg = strings.ToValidUTF8(msg[:maxUpdateError], "")
	}
	runner := runnerFrom(r)
	changed, err := s.Store.ReportRunnerUpdate(r.Context(), runner.ID, req.RequestID, req.State, msg)
	if err != nil {
		s.Fail(w, err)
		return
	}
	if changed {
		s.Broker.PublishGlobal("runner.updated", map[string]any{"id": runner.ID})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"accepted": changed})
}
