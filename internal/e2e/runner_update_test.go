package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/runnerapi"
	"github.com/j75689/cueflow/internal/store"
	"github.com/j75689/cueflow/internal/version"
)

// Only the admin can ask a runner to update, and only an older one; its claim answers then carry the request
// until it reports on it, a report for an older request changes nothing, and a claim with the target version
// marks it updated.
func TestRunnerUpdateRequest(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.server.AdminToken = "admin-secret"

	register := func(name, v string) (uuid.UUID, string) {
		t.Helper()
		tok, _, err := e.store.CreateRegistration(ctx, nil, nil, 0, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		r, token, err := e.store.RegisterRunner(ctx, tok, name, v, "linux/amd64", nil, 1)
		if err != nil {
			t.Fatal(err)
		}
		return r.ID, token
	}
	oldID, oldToken := register("old", "0.1.0")
	sameID, sameToken := register("same", version.Version)
	futureID, _ := register("future", "99.0.0")
	blankID, _ := register("blank", "")
	var agent store.Agent
	if err := json.Unmarshal(e.adminDo(t, "POST", "/api/v1/agents", "admin-secret", map[string]any{"name": "A", "slug": "a"}, http.StatusCreated), &agent); err != nil {
		t.Fatal(err)
	}
	_, agentToken, err := e.store.CreateAgentToken(ctx, agent.ID, "ci")
	if err != nil {
		t.Fatal(err)
	}

	path := "/api/v1/runners/" + oldID.String() + "/update"
	for name, tok := range map[string]string{"no token": "", "runner token": oldToken, "agent token": agentToken} {
		t.Run(name, func(t *testing.T) {
			e.adminDo(t, "POST", path, tok, nil, http.StatusUnauthorized)
		})
	}
	for _, id := range []uuid.UUID{sameID, futureID, blankID} {
		e.adminDo(t, "POST", "/api/v1/runners/"+id.String()+"/update", "admin-secret", nil, http.StatusConflict)
	}
	var pending store.Runner
	if err := json.Unmarshal(e.adminDo(t, "POST", path, "admin-secret", nil, http.StatusAccepted), &pending); err != nil {
		t.Fatal(err)
	}
	if pending.UpdateState != runnerapi.UpdatePending || pending.UpdateTarget != version.Version || pending.UpdateRequestID == "" || pending.UpdateStateAt == nil {
		t.Fatalf("after Update now: %+v", pending)
	}

	now := 0
	claimStatus := func(token, v string, status int) http.Header {
		t.Helper()
		resp := e.runnerPost(t, "/jobs/claim", token, runnerapi.ClaimRequest{Protocol: runnerapi.ProtocolVersion, Wait: &now, Version: v})
		if resp.StatusCode != status {
			t.Fatalf("claim: %d, want %d", resp.StatusCode, status)
		}
		return resp.Header
	}
	claim := func(token, v string) http.Header { t.Helper(); return claimStatus(token, v, http.StatusNoContent) }
	if h := claim(oldToken, "0.1.0"); h.Get(runnerapi.UpdateHeader) != version.Version || h.Get(runnerapi.UpdateIDHeader) != pending.UpdateRequestID {
		t.Fatalf("an outdated runner with a pending request is asked to update: %v", h)
	}
	// A busy runner gets a job on every claim: the answer that hands one out asks too.
	org, err := e.store.DefaultOrg(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var task store.Task
	if err := json.Unmarshal(e.adminDo(t, "POST", "/api/v1/tasks", "admin-secret", map[string]any{"title": "T", "assignee_agent_id": agent.ID}, http.StatusCreated), &task); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateRunnerJob(ctx, store.NewRunnerJob{OrgID: org.ID, TaskID: task.ID, Payload: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if h := claimStatus(oldToken, "0.1.0", http.StatusOK); h.Get(runnerapi.UpdateHeader) != version.Version || h.Get(runnerapi.UpdateIDHeader) != pending.UpdateRequestID {
		t.Fatalf("a claim answered with a job asks an outdated runner with a pending request to update: %v", h)
	}
	if h := claim(sameToken, version.Version); h.Get(runnerapi.UpdateHeader) != "" || h.Get(runnerapi.UpdateIDHeader) != "" {
		t.Fatalf("a runner with no request is not asked: %v", h)
	}

	report := func(id, state, errMsg string, status int) bool {
		t.Helper()
		resp := e.runnerPost(t, "/update", oldToken, runnerapi.UpdateReport{Protocol: runnerapi.ProtocolVersion, RequestID: id,
			Target: version.Version, State: state, Error: errMsg})
		if resp.StatusCode != status {
			t.Fatalf("report %s: %d, want %d", state, resp.StatusCode, status)
		}
		var out struct {
			Accepted bool `json:"accepted"`
		}
		_ = json.Unmarshal(resp.body, &out)
		return out.Accepted
	}
	report(pending.UpdateRequestID, runnerapi.UpdatePending, "", http.StatusBadRequest)
	report(pending.UpdateRequestID, "done", "", http.StatusBadRequest)
	if report(uuid.NewString(), runnerapi.UpdateDownloading, "", http.StatusOK) {
		t.Fatal("a report for another request must be ignored")
	}
	if got := e.runner(t, oldID); got.UpdateState != runnerapi.UpdatePending {
		t.Fatalf("a stale report changed the state: %+v", got)
	}
	if !report(pending.UpdateRequestID, runnerapi.UpdateDownloading, "", http.StatusOK) {
		t.Fatal("the runner's report was not accepted")
	}
	if h := claim(oldToken, "0.1.0"); h.Get(runnerapi.UpdateHeader) != "" {
		t.Fatalf("a runner that took the request is not asked again: %v", h)
	}
	report(pending.UpdateRequestID, runnerapi.UpdateFailed, "verify: bad signature", http.StatusOK)
	if got := e.runner(t, oldID); got.UpdateState != runnerapi.UpdateFailed || got.UpdateError != "verify: bad signature" {
		t.Fatalf("after failed: %+v", got)
	}

	// Update now again is a new request: the runner tries again.
	var again store.Runner
	_ = json.Unmarshal(e.adminDo(t, "POST", path, "admin-secret", nil, http.StatusAccepted), &again)
	if again.UpdateRequestID == pending.UpdateRequestID || again.UpdateState != runnerapi.UpdatePending || again.UpdateError != "" {
		t.Fatalf("a second request: %+v", again)
	}
	claim(oldToken, version.Version)
	if got := e.runner(t, oldID); got.UpdateState != runnerapi.UpdateUpdated || got.Version != version.Version {
		t.Fatalf("a runner that claims with the target version is updated: %+v", got)
	}
}

type runnerResponse struct {
	*http.Response
	body []byte
}

// runnerPost posts body to the runner API with token.
func (e *env) runnerPost(t *testing.T, path, token string, body any) runnerResponse {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, e.api.URL+runnerapi.BasePath+path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return runnerResponse{resp, data}
}

// adminDo calls the admin API with token and checks the status.
func (e *env) adminDo(t *testing.T, method, path, token string, body any, status int) []byte {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, e.api.URL+path, r)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		t.Fatalf("%s %s: %d %s, want %d", method, path, resp.StatusCode, data, status)
	}
	return data
}

func (e *env) runner(t *testing.T, id uuid.UUID) *store.Runner {
	t.Helper()
	r, err := e.store.GetRunner(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
