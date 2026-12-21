package e2e

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/deliverable"
	"github.com/j75689/cueflow/internal/store"
)

// Approving is for the version the reviewer saw (#182): an item revised since answers 409
// version_conflict, single or in bulk, stays PENDING_REVIEW and nothing acts on it; the current version
// goes through, and an approve without a version is refused.
func TestApproveChecksReviewedVersion(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	fake := &actionServer{}
	var action, publisher store.Connector
	if code := e.do("POST", "/connectors", map[string]any{"name": "Wiki", "type": "mcp_action",
		"config": map[string]any{"endpoint_url": fake.start(t).URL}}, &action); code != 201 {
		t.Fatalf("create action connector: %d", code)
	}
	if code := e.do("POST", "/connectors", map[string]any{"name": "Publisher", "type": "mcp_publisher", "config": map[string]any{
		"endpoint_url": os.Getenv("PUBLISHER_URL") + "/mcp", "auth_token": "pub-token"}}, &publisher); code != 201 {
		t.Fatalf("create publisher: %d", code)
	}
	acted := func() int { return len(fake.calls()) + len(e.mock.Posts()) }

	for _, tc := range []struct {
		kind    string
		payload func(content string) map[string]any
		extra   map[string]any
	}{
		{"document", func(c string) map[string]any { return map[string]any{"content": c} }, map[string]any{"action_connector_id": action.ID}},
		{"post", func(c string) map[string]any {
			return map[string]any{"content": c, "platforms": []string{"threads"}, "accounts": []string{"th1"}, "publisher_connector_id": publisher.ID}
		}, nil},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			create := func(title string) deliverable.Deliverable {
				body := map[string]any{"kind": tc.kind, "title": title, "payload": tc.payload("v1 of " + title), "submit": true}
				for k, v := range tc.extra {
					body[k] = v
				}
				var d deliverable.Deliverable
				if code := e.do("POST", "/deliverables", body, &d); code != 201 {
					t.Fatalf("create %s: %d", title, code)
				}
				return d
			}
			// An agent revises it after the reviewer opened v1.
			revise := func(d deliverable.Deliverable) *deliverable.Deliverable {
				raw, _ := json.Marshal(tc.payload("v2 of " + d.Title))
				v2, err := e.ds.Update(ctx, d.ID, d.Version, deliverable.Patch{Payload: raw}, deliverable.ActorAgent, "revised")
				if err != nil || v2.Version != d.Version+1 {
					t.Fatalf("revise %s: %+v %v", d.Title, v2, err)
				}
				return v2
			}
			untouched := func(step string, id uuid.UUID, before int) {
				t.Helper()
				e.deliverer.Tick(ctx)
				got, _ := e.ds.Get(ctx, id)
				audit, _ := e.ds.AuditLogs(ctx, id)
				if got.Status != deliverable.StatusPendingReview || audit[len(audit)-1].Action != deliverable.ActionEdited || acted() != before {
					t.Fatalf("%s: %s, last audit %s, acted %d→%d", step, got.Status, audit[len(audit)-1].Action, before, acted())
				}
			}
			var apiErr struct {
				Error struct{ Code, Message string }
			}

			v1 := create("single")
			v2 := revise(v1)
			before := acted()
			if code := e.do("POST", "/deliverables/"+v1.ID.String()+"/approve", map[string]any{"version": v1.Version}, &apiErr); code != 409 || apiErr.Error.Code != "version_conflict" {
				t.Fatalf("approve v1: %d %+v", code, apiErr)
			}
			untouched("stale approve", v1.ID, before)
			if code := e.do("POST", "/deliverables/"+v1.ID.String()+"/approve", map[string]any{"note": "lgtm"}, &apiErr); code != 400 || apiErr.Error.Code != "invalid_argument" {
				t.Fatalf("approve without a version: %d %+v", code, apiErr)
			}
			if code := e.do("POST", "/deliverables/"+v1.ID.String()+"/approve", nil, &apiErr); code != 400 || apiErr.Error.Code != "invalid_argument" {
				t.Fatalf("approve with no body: %d %+v", code, apiErr)
			}
			untouched("approve without a version", v1.ID, before)

			// Bulk: the stale item fails alone, the current one goes through.
			stale, current := create("bulk stale"), create("bulk current")
			revise(stale)
			var res struct {
				OK     []uuid.UUID `json:"ok"`
				Failed []struct{ ID, Code, Message string }
			}
			if code := e.do("POST", "/deliverables/bulk", map[string]any{"action": "approve", "items": []map[string]any{
				{"id": stale.ID, "version": stale.Version}, {"id": current.ID, "version": current.Version}}}, &res); code != 200 {
				t.Fatalf("bulk: %d", code)
			}
			if len(res.OK) != 1 || res.OK[0] != current.ID || len(res.Failed) != 1 || res.Failed[0].ID != stale.ID.String() || res.Failed[0].Code != "version_conflict" {
				t.Fatalf("bulk result: %+v", res)
			}
			e.deliverer.Tick(ctx)
			if d, _ := e.ds.Get(ctx, current.ID); d.Status != deliverable.StatusDone {
				t.Fatalf("current bulk item: %+v", d)
			}
			untouched("stale bulk item", stale.ID, acted())

			// The version the reviewer has now goes through, and v2 is what acts.
			var got deliverable.Deliverable
			if code := e.do("POST", "/deliverables/"+v1.ID.String()+"/approve", map[string]any{"version": v2.Version}, &got); code != 200 || got.Status != deliverable.StatusApproved {
				t.Fatalf("approve v2: %d %+v", code, got)
			}
			e.deliverer.Tick(ctx)
			if d, _ := e.ds.Get(ctx, v1.ID); d.Status != deliverable.StatusDone {
				t.Fatalf("v2 after approve: %+v", d)
			}
			var handed string
			if tc.kind == "document" {
				calls := fake.calls()
				handed = calls[len(calls)-1]["payload"].(map[string]any)["content"].(string)
			} else {
				posts := e.mock.Posts()
				handed = posts[len(posts)-1].Text()
			}
			if !strings.Contains(handed, "v2 of single") {
				t.Fatalf("acted on %q, want v2", handed)
			}
		})
	}
}

// A bulk approve with an item missing its version is refused whole (#182): the valid item named before
// it does not move either, and neither does an old-shape ids request.
func TestBulkApproveWithoutVersionMovesNothing(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	fake := &actionServer{}
	var action store.Connector
	if code := e.do("POST", "/connectors", map[string]any{"name": "Wiki", "type": "mcp_action",
		"config": map[string]any{"endpoint_url": fake.start(t).URL}}, &action); code != 201 {
		t.Fatalf("create action connector: %d", code)
	}
	var b, c deliverable.Deliverable
	for title, d := range map[string]*deliverable.Deliverable{"B": &b, "C": &c} {
		if code := e.do("POST", "/deliverables", map[string]any{"kind": "document", "title": title,
			"payload": map[string]any{"content": title}, "action_connector_id": action.ID, "submit": true}, d); code != 201 {
			t.Fatalf("create %s: %d", title, code)
		}
	}

	for name, body := range map[string]map[string]any{
		"item without a version": {"action": "approve", "items": []map[string]any{{"id": b.ID, "version": b.Version}, {"id": c.ID}}},
		"ids":                    {"action": "approve", "ids": []string{b.ID.String(), c.ID.String()}},
	} {
		var apiErr struct {
			Error struct{ Code, Message string }
		}
		if code := e.do("POST", "/deliverables/bulk", body, &apiErr); code != 400 || apiErr.Error.Code != "invalid_argument" {
			t.Fatalf("%s: %d %+v", name, code, apiErr)
		}
		e.deliverer.Tick(ctx)
		for _, d := range []deliverable.Deliverable{b, c} {
			if got, _ := e.ds.Get(ctx, d.ID); got.Status != deliverable.StatusPendingReview || got.Version != d.Version {
				t.Fatalf("%s: %s moved to %s v%d", name, d.Title, got.Status, got.Version)
			}
		}
		if n := len(fake.calls()); n != 0 {
			t.Fatalf("%s: action ran %d times", name, n)
		}
	}
}
