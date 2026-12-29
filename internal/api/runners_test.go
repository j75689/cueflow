package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/domain"
	"github.com/j75689/cueflow/internal/store"
)

type tokenStore struct {
	store.Backend
	err error
}

func (s tokenStore) RunnerByToken(context.Context, string) (*store.Runner, error) {
	return &store.Runner{}, s.err
}

// Only a token the store doesn't know is refused: a runner stops its agents on a 401, so a failed lookup must
// not look like one.
func TestRunnerAuth(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"known", nil, http.StatusNoContent},
		{"revoked", domain.ErrNotFound, http.StatusUnauthorized},
		{"database down", errors.New("dial db.internal: connection refused"), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{Store: tokenStore{err: tc.err}, Logger: slog.New(slog.DiscardHandler)}
			h := s.runnerAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", "/jobs/x/events", nil))
			if revoked := strings.Contains(w.Body.String(), `"runner_revoked"`); revoked != (tc.status == http.StatusUnauthorized) {
				t.Errorf("says revoked: %v (%s)", revoked, w.Body)
			}
			if w.Code != tc.status || strings.Contains(w.Body.String(), "db.internal") {
				t.Errorf("got %d %s, want %d without the error's text", w.Code, w.Body, tc.status)
			}
		})
	}
}

// pollStore has no work; the runner looks like cur, or can't be read, once the poll is under way.
type pollStore struct {
	store.Backend
	cur *store.Runner
	err error
}

func (s pollStore) ReportRunner(_ context.Context, r *store.Runner, _ string, _ int) (*store.Runner, bool, error) {
	return r, false, nil
}

func (s pollStore) ClaimRunnerJob(context.Context, *store.Runner) (*store.RunnerJob, error) {
	return nil, nil
}

func (s pollStore) GetRunner(context.Context, uuid.UUID) (*store.Runner, error) { return s.cur, s.err }

// A runner revoked or disabled during a long poll is told so. One that can't be read just then is not: it would
// exit on a 401, while it asks again after a 500.
func TestRunnerClaimChecksRunnerMidPoll(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cur    *store.Runner
		err    error
		status int
	}{
		{"active", &store.Runner{IsActive: true}, nil, http.StatusNoContent},
		{"disabled", &store.Runner{}, nil, http.StatusUnauthorized},
		{"revoked", nil, domain.ErrNotFound, http.StatusUnauthorized},
		{"database down", nil, errors.New("connection refused"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel() // each waits for the poll's next look, a second
			s := &Server{Store: pollStore{cur: tc.cur, err: tc.err}, Logger: slog.New(slog.DiscardHandler)}
			r := httptest.NewRequest("POST", "/jobs/claim", strings.NewReader(`{"protocol":1,"wait":2}`))
			r = r.WithContext(context.WithValue(r.Context(), runnerCtxKey{}, &store.Runner{IsActive: true}))
			w := httptest.NewRecorder()
			s.runnerClaim(w, r)
			if w.Code != tc.status {
				t.Errorf("got %d %s, want %d", w.Code, w.Body, tc.status)
			}
			if revoked := strings.Contains(w.Body.String(), `"runner_revoked"`); revoked != (tc.status == http.StatusUnauthorized) {
				t.Errorf("says revoked: %v (%s)", revoked, w.Body)
			}
		})
	}
}
