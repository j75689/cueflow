package e2e

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/store"
)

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
