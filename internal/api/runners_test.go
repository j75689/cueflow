package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
