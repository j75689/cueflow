package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/j75689/cueflow/internal/deliverable"
	"github.com/j75689/cueflow/internal/llm"
	"github.com/j75689/cueflow/internal/store"
)

// An agent chooses which of its action connectors a deliverable goes to once approved: with one it
// is preset, with several the agent picks or leaves it to the reviewer, an unknown name is refused,
// and the reviewer's pick at approval wins.
func TestAgentChoosesDeliverableAction(t *testing.T) {
	e, team := crewSetup(t)
	ctx := context.Background()
	chief := team["chief"]
	fakeA, fakeB := &actionServer{}, &actionServer{}
	tsA, tsB := fakeA.start(t), fakeB.start(t)
	var wikiA, wikiB, other store.Connector
	e.do("POST", "/connectors", map[string]any{"name": "Wiki A", "type": "mcp_action",
		"config": map[string]any{"endpoint_url": tsA.URL, "description": "Product A docs"}}, &wikiA)
	e.do("POST", "/connectors", map[string]any{"name": "Wiki B", "type": "mcp_action",
		"config": map[string]any{"endpoint_url": tsB.URL}}, &wikiB)
	e.do("POST", "/connectors", map[string]any{"name": "wiki a", "type": "mcp_action",
		"config": map[string]any{"endpoint_url": tsB.URL}}, &other)

	// (e) Only action connectors, with distinct names.
	if len(chief.ActionConnectorIDs) != 0 || chief.ActionConnectorIDs == nil {
		t.Fatalf("new agent's action connectors: %#v", chief.ActionConnectorIDs)
	}
	var apiErr struct {
		Error struct{ Message string } `json:"error"`
	}
	var feed store.Connector
	e.do("POST", "/connectors", map[string]any{"name": "Feed", "type": "rss", "config": map[string]any{"url": "http://example.invalid/feed"}}, &feed)
	if code := e.do("PATCH", "/agents/"+chief.ID.String(), map[string]any{"action_connector_ids": []string{feed.ID.String()}}, &apiErr); code != 400 ||
		!strings.Contains(apiErr.Error.Message, "is not an action connector") {
		t.Fatalf("non-action connector accepted: %d %+v", code, apiErr)
	}
	if code := e.do("PATCH", "/agents/"+chief.ID.String(), map[string]any{"action_connector_ids": []string{wikiA.ID.String(), other.ID.String()}}, &apiErr); code != 400 ||
		!strings.Contains(apiErr.Error.Message, "distinct names") {
		t.Fatalf("same-named actions accepted: %d %+v", code, apiErr)
	}
	if code := e.do("PATCH", "/agents/"+chief.ID.String(), map[string]any{"action_connector_ids": []string{wikiA.ID.String(), wikiA.ID.String()}}, &apiErr); code != 400 ||
		!strings.Contains(apiErr.Error.Message, "listed twice") {
		t.Fatalf("repeated action accepted: %d %+v", code, apiErr)
	}

	// run has the chief call create_deliverable once per args and returns the tool it was offered,
	// the tool results and the task's deliverables.
	run := func(args ...map[string]any) (llm.Tool, []llm.Message, []*deliverable.Deliverable) {
		var offered llm.Tool
		var results []llm.Message
		setScript(t, func(t *testing.T, req llm.Request) llm.Message {
			for _, tl := range req.Tools {
				if tl.Name == "create_deliverable" {
					offered = tl
				}
			}
			if results = toolResults(req); len(results) == 0 {
				var pairs []any
				for _, a := range args {
					a["title"], a["payload"] = "Release notes", map[string]any{"content": "# Notes"}
					pairs = append(pairs, "create_deliverable", a)
				}
				return calls(pairs...)
			}
			return calls("complete_task", map[string]any{"summary": "done"})
		})
		var task store.Task
		e.do("POST", "/tasks", map[string]any{"title": "Write the release notes", "assignee_agent_id": chief.ID}, &task)
		e.crew.RunPending(ctx, 2)
		refs, err := e.ds.ForTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		var ds []*deliverable.Deliverable
		for _, r := range refs {
			d, _ := e.ds.Get(ctx, r.ID)
			ds = append(ds, d)
		}
		return offered, results, ds
	}
	actionOf := func(d *deliverable.Deliverable) string {
		switch {
		case d.ActionConnectorID == nil:
			return ""
		case *d.ActionConnectorID == wikiA.ID:
			return "A"
		case *d.ActionConnectorID == wikiB.ID:
			return "B"
		}
		return "?"
	}

	// Without action connectors there is nothing to choose.
	offered, _, ds := run(map[string]any{})
	if strings.Contains(string(mustJSON(t, offered.Schema)), `"action"`) || len(ds) != 1 || actionOf(ds[0]) != "" {
		t.Fatalf("no actions: %s %+v", mustJSON(t, offered.Schema), ds)
	}

	// (a) One action: omitted → preset to it.
	if code := e.do("PATCH", "/agents/"+chief.ID.String(), map[string]any{"action_connector_ids": []string{wikiA.ID.String()}}, nil); code != 200 {
		t.Fatalf("set one action: %d", code)
	}
	offered, results, ds := run(map[string]any{})
	if !strings.Contains(offered.Description, "- Wiki A: Product A docs") || len(ds) != 1 || actionOf(ds[0]) != "A" ||
		!strings.Contains(results[0].Content, "Once approved it goes to Wiki A.") {
		t.Fatalf("one action: %q %+v %+v", offered.Description, results, ds)
	}
	presetA := ds[0]
	// It is preset, not published: nothing acts on it before a human approves.
	e.deliverer.Tick(ctx)
	if d, _ := e.ds.Get(ctx, presetA.ID); d.Status != deliverable.StatusPendingReview || len(fakeA.calls()) != 0 {
		t.Fatalf("preset before approval: %s, %d calls", d.Status, len(fakeA.calls()))
	}

	// (b) Two actions: the agent picks B, or leaves it to the reviewer.
	var got store.Agent
	if code := e.do("PATCH", "/agents/"+chief.ID.String(), map[string]any{"action_connector_ids": []string{wikiA.ID.String(), wikiB.ID.String()}}, &got); code != 200 ||
		len(got.ActionConnectorIDs) != 2 {
		t.Fatalf("set two actions: %d %+v", code, got.ActionConnectorIDs)
	}
	offered, results, ds = run(map[string]any{"action": "wiki b"}, map[string]any{})
	if !strings.Contains(string(mustJSON(t, offered.Schema)), `"enum":["Wiki A","Wiki B"]`) || len(ds) != 2 {
		t.Fatalf("two actions: %s %+v", mustJSON(t, offered.Schema), ds)
	}
	byAction := map[string]int{}
	for _, d := range ds {
		byAction[actionOf(d)]++
	}
	if byAction["B"] != 1 || byAction[""] != 1 || !strings.Contains(results[1].Content, "The reviewer chooses where it goes.") {
		t.Fatalf("two actions, B and omitted: %v %+v", byAction, results)
	}

	// (c) An unknown name is refused, and nothing is created.
	_, results, ds = run(map[string]any{"action": "Nope"})
	if len(ds) != 0 || !strings.HasPrefix(results[0].Content, "error:") ||
		!strings.Contains(results[0].Content, `unknown action "Nope"; choose one of: Wiki A, Wiki B`) {
		t.Fatalf("unknown action: %+v %+v", results, ds)
	}

	// (d) The reviewer's pick at approval wins over the agent's preset.
	if code := e.do("POST", "/deliverables/"+presetA.ID.String()+"/approve", map[string]any{"version": presetA.Version, "action_connector_id": wikiB.ID}, nil); code != 200 {
		t.Fatalf("approve: %d", code)
	}
	e.deliverer.Tick(ctx)
	d, _ := e.ds.Get(ctx, presetA.ID)
	if d.Status != deliverable.StatusDone || actionOf(d) != "B" || len(fakeA.calls()) != 0 || len(fakeB.calls()) != 1 {
		t.Fatalf("reviewer's pick: %+v (A %d, B %d calls)", d, len(fakeA.calls()), len(fakeB.calls()))
	}
}

// A built-in kind (post) is published by its own step, so an agent's post takes no action: not
// its only action by default, and an action it names is ignored with a note, not refused.
func TestBuiltInKindIgnoresAction(t *testing.T) {
	e, team := crewSetup(t)
	ctx := context.Background()
	chief := team["chief"]
	fake := &actionServer{}
	ts := fake.start(t)
	var wikiA store.Connector
	e.do("POST", "/connectors", map[string]any{"name": "Wiki A", "type": "mcp_action", "config": map[string]any{"endpoint_url": ts.URL}}, &wikiA)
	if code := e.do("PATCH", "/agents/"+chief.ID.String(), map[string]any{"action_connector_ids": []string{wikiA.ID.String()}}, nil); code != 200 {
		t.Fatalf("set one action: %d", code)
	}

	var offered llm.Tool
	var results []llm.Message
	setScript(t, func(t *testing.T, req llm.Request) llm.Message {
		for _, tl := range req.Tools {
			if tl.Name == "create_deliverable" {
				offered = tl
			}
		}
		if results = toolResults(req); len(results) == 0 {
			post := func(title string) map[string]any {
				return map[string]any{"kind": "post", "title": title, "payload": map[string]any{"content": "hi", "platforms": []string{"threads"}}}
			}
			named := post("Named")
			named["action"] = "Wiki A"
			return calls("create_deliverable", post("Omitted"), "create_deliverable", named)
		}
		return calls("complete_task", map[string]any{"summary": "done"})
	})
	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "Announce the release", "assignee_agent_id": chief.ID}, &task)
	e.crew.RunPending(ctx, 2)
	refs, err := e.ds.ForTask(ctx, task.ID)
	if err != nil || len(refs) != 2 || len(results) != 2 {
		t.Fatalf("posts: %+v %v, results %+v", refs, err, results)
	}
	for _, r := range refs {
		if d, _ := e.ds.Get(ctx, r.ID); d.ActionConnectorID != nil {
			t.Errorf("post %q preset to action %s", d.Title, d.ActionConnectorID)
		}
	}
	const own = "Once approved, kind post is published by its own step, not through an action."
	if !strings.Contains(results[0].Content, own) || strings.Contains(results[0].Content, "Wiki A") {
		t.Errorf("omitted action: %q", results[0].Content)
	}
	if strings.HasPrefix(results[1].Content, "error:") || !strings.Contains(results[1].Content, own) ||
		!strings.Contains(results[1].Content, `Ignored action "Wiki A".`) {
		t.Errorf("named action: %q", results[1].Content)
	}
	if !strings.Contains(string(mustJSON(t, offered.Schema)), "Default: Wiki A. Ignored for kinds that publish by their own step: post.") {
		t.Errorf("action help: %s", mustJSON(t, offered.Schema))
	}
}

// A linked action connector renamed to a clash or deleted does not block agent updates that leave
// the action connectors alone, such as the pause toggle.
func TestAgentUpdateKeepsStaleActions(t *testing.T) {
	e, team := crewSetup(t)
	chief := team["chief"]
	var wikiA, wikiB store.Connector
	e.do("POST", "/connectors", map[string]any{"name": "Wiki A", "type": "mcp_action", "config": map[string]any{"endpoint_url": "http://example.invalid/a"}}, &wikiA)
	e.do("POST", "/connectors", map[string]any{"name": "Wiki B", "type": "mcp_action", "config": map[string]any{"endpoint_url": "http://example.invalid/b"}}, &wikiB)
	if code := e.do("PATCH", "/agents/"+chief.ID.String(), map[string]any{"action_connector_ids": []string{wikiA.ID.String(), wikiB.ID.String()}}, nil); code != 200 {
		t.Fatalf("link actions: %d", code)
	}
	pause := func(step string, active bool) {
		t.Helper()
		var got store.Agent
		if code := e.do("PATCH", "/agents/"+chief.ID.String(), map[string]any{"is_active": active}, &got); code != 200 ||
			got.IsActive != active || len(got.ActionConnectorIDs) != 2 {
			t.Fatalf("%s: %d %+v", step, code, got)
		}
	}

	if code := e.do("PATCH", "/connectors/"+wikiB.ID.String(), map[string]any{"name": "wiki a"}, nil); code != 200 {
		t.Fatalf("rename: %d", code)
	}
	pause("after rename to a clash", false)
	if code := e.do("PATCH", "/agents/"+chief.ID.String(), map[string]any{"action_connector_ids": []string{wikiA.ID.String(), wikiB.ID.String()}}, nil); code != 400 {
		t.Fatalf("sending the clashing list must still be refused: %d", code)
	}

	if code := e.do("DELETE", "/connectors/"+wikiB.ID.String(), nil, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	pause("after delete", true)
	var got store.Agent
	if code := e.do("PATCH", "/agents/"+chief.ID.String(), map[string]any{"action_connector_ids": []string{wikiA.ID.String()}}, &got); code != 200 ||
		len(got.ActionConnectorIDs) != 1 {
		t.Fatalf("unlink the deleted one: %d %+v", code, got.ActionConnectorIDs)
	}
}

// An item approved with no action chosen runs nothing, even with active action connectors: it is
// DONE with no call made, and GET /connectors marks no action connector as default. Other kinds
// keep their default.
func TestDefaultActionConnector(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	fakeAlpha, fakeZeta := &actionServer{}, &actionServer{}
	var alpha, zeta, rt store.Connector
	e.do("POST", "/connectors", map[string]any{"name": "Alpha", "type": "mcp_action",
		"config": map[string]any{"endpoint_url": fakeAlpha.start(t).URL}}, &alpha)
	e.do("POST", "/connectors", map[string]any{"name": "Zeta", "type": "mcp_action",
		"config": map[string]any{"endpoint_url": fakeZeta.start(t).URL}}, &zeta)
	e.do("POST", "/connectors", map[string]any{"name": "Self-driven", "type": "external", "config": map[string]any{}}, &rt)
	// Another runtime connector, newer though it sorts first by name: the oldest active one stays the default.
	var newer store.Connector
	e.do("POST", "/connectors", map[string]any{"name": "Another", "type": "external", "config": map[string]any{}}, &newer)
	if n, err := e.db.Update(ctx, "connectors", map[string]any{"created_at": time.Now().Add(-time.Hour).UTC()}, map[string]any{"id": rt.ID}); err != nil || n != 1 {
		t.Fatalf("backdate: %d %v", n, err)
	}

	var list []struct {
		Name      string `json:"name"`
		IsDefault bool   `json:"is_default"`
	}
	e.do("GET", "/connectors", nil, &list)
	var defaults []string
	for _, c := range list {
		if c.IsDefault {
			defaults = append(defaults, c.Name)
		}
	}
	if len(list) != 4 || strings.Join(defaults, ",") != rt.Name {
		t.Fatalf("listed %+v, defaults %v, want only %s", list, defaults, rt.Name)
	}

	var d deliverable.Deliverable
	e.do("POST", "/deliverables", map[string]any{"kind": "document", "title": "Memo", "payload": map[string]any{"content": "x"}, "submit": true}, &d)
	if code := e.do("POST", "/deliverables/"+d.ID.String()+"/approve", map[string]any{"version": d.Version}, nil); code != 200 {
		t.Fatalf("approve: %d", code)
	}
	e.deliverer.Tick(ctx)
	got, _ := e.ds.Get(ctx, d.ID)
	if got.Status != deliverable.StatusDone || len(got.ExternalIDs) != 0 {
		t.Fatalf("not done: %+v", got)
	}
	if n := len(fakeAlpha.calls()) + len(fakeZeta.calls()); n != 0 {
		t.Fatalf("an item with no action chosen ran %d action calls", n)
	}
	var audit []deliverable.AuditLog
	e.do("GET", "/deliverables/"+d.ID.String()+"/audit", nil, &audit)
	if last := audit[len(audit)-1]; last.Action != deliverable.ActionDone || last.Note != "approved; no action chosen, nothing to run" {
		t.Fatalf("last audit: %+v", last)
	}
}

// An action connector a deliverable chose can't be deleted until the item is done or rejected (a
// FAILED one counts: it can be retried), so the choice is never cleared to "nothing to run". Deactivated
// instead, the item fails naming it; it never falls back to another connector.
func TestPickedActionGone(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	fake, spare := &actionServer{}, &actionServer{}
	var pick, other store.Connector
	e.do("POST", "/connectors", map[string]any{"name": "Spare", "type": "mcp_action",
		"config": map[string]any{"endpoint_url": spare.start(t).URL}}, &other)
	e.do("POST", "/connectors", map[string]any{"name": "Pick", "type": "mcp_action",
		"config": map[string]any{"endpoint_url": fake.start(t).URL}}, &pick)
	var d deliverable.Deliverable
	e.do("POST", "/deliverables", map[string]any{"kind": "document", "title": "Memo", "payload": map[string]any{"content": "x"},
		"action_connector_id": pick.ID, "submit": true}, &d)

	refused := func(step string) {
		t.Helper()
		var res struct {
			Error struct{ Code string } `json:"error"`
		}
		if code := e.do("DELETE", "/connectors/"+pick.ID.String(), nil, &res); code != 409 || res.Error.Code != "in_use" {
			t.Fatalf("%s: delete: %d %+v", step, code, res)
		}
		got, _ := e.ds.Get(ctx, d.ID)
		if got.ActionConnectorID == nil || *got.ActionConnectorID != pick.ID {
			t.Fatalf("%s: pick cleared: %+v", step, got)
		}
	}
	refused("pending review")
	if code := e.do("POST", "/deliverables/"+d.ID.String()+"/approve", map[string]any{"version": d.Version}, nil); code != 200 {
		t.Fatalf("approve: %d", code)
	}
	refused("approved")

	e.do("PATCH", "/connectors/"+pick.ID.String(), map[string]any{"is_active": false}, nil)
	e.deliverer.Tick(ctx)
	got, _ := e.ds.Get(ctx, d.ID)
	if got.Status != deliverable.StatusFailed || !strings.Contains(got.ErrorMessage, `"Pick"`) || len(fake.calls())+len(spare.calls()) != 0 {
		t.Fatalf("deactivated pick: %+v, calls %d/%d", got, len(fake.calls()), len(spare.calls()))
	}
	refused("failed")

	e.do("PATCH", "/connectors/"+pick.ID.String(), map[string]any{"is_active": true}, nil)
	if code := e.do("POST", "/deliverables/"+d.ID.String()+"/retry", nil, nil); code != 200 {
		t.Fatalf("retry: %d", code)
	}
	e.deliverer.Tick(ctx)
	if got, _ := e.ds.Get(ctx, d.ID); got.Status != deliverable.StatusDone || len(fake.calls()) != 1 || len(spare.calls()) != 0 {
		t.Fatalf("retry: %+v, calls %d/%d", got, len(fake.calls()), len(spare.calls()))
	}
	if code := e.do("DELETE", "/connectors/"+pick.ID.String(), nil, nil); code != 204 {
		t.Fatalf("delete once done: %d", code)
	}
}

// On PostgreSQL, deleting a connector while an approve that chooses it has not committed yet waits for
// it and is then refused: it must not go through and clear the pick, which would leave the item done
// with nothing run.
func TestPickedActionDeleteRacesApprove(t *testing.T) {
	e := setup(t)
	pool := pgOnly(t, e)
	ctx := context.Background()
	fake := &actionServer{}
	var pick store.Connector
	e.do("POST", "/connectors", map[string]any{"name": "Pick", "type": "mcp_action",
		"config": map[string]any{"endpoint_url": fake.start(t).URL}}, &pick)
	var d deliverable.Deliverable
	e.do("POST", "/deliverables", map[string]any{"kind": "document", "title": "Memo", "payload": map[string]any{"content": "x"},
		"submit": true}, &d)

	// What approving with action_connector_id writes, not committed yet.
	approve, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer approve.Rollback(ctx)
	if _, err := approve.Exec(ctx, `UPDATE deliverables SET status='APPROVED', action_connector_id=$1 WHERE id=$2`,
		pick.ID, d.ID); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() { deleted <- e.store.DeleteConnector(ctx, pick.ID) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var waiting int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the delete did not wait for the approve")
		}
	}
	if err := approve.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; !errors.Is(err, store.ErrConnectorInUse) {
		t.Fatalf("delete during approve: %v, want ErrConnectorInUse", err)
	}
	e.deliverer.Tick(ctx)
	if got, _ := e.ds.Get(ctx, d.ID); got.Status != deliverable.StatusDone || got.ActionConnectorID == nil || len(fake.calls()) != 1 {
		t.Fatalf("after approve: %+v, calls %d", got, len(fake.calls()))
	}
}

func mustJSON(t *testing.T, v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
