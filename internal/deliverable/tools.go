package deliverable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/connector"
	"github.com/j75689/cueflow/internal/crew"
	"github.com/j75689/cueflow/internal/domain"
	"github.com/j75689/cueflow/internal/store"
	"github.com/j75689/cueflow/internal/textutil"
)

const maxPerRun = 10

// registerTools adds the deliverables capability to the crew: tools that write deliverables into
// the review queue and revise the ones still pending. Nothing here acts: the worker does, after a
// human approved.
func registerTools() {
	crew.RegisterCapability(crew.Capability{ID: "deliverables", Name: "Deliverables", Default: true,
		Description: "Produce documents and other deliverables for human review, and revise them while they are pending.",
		Prompt: func(a *store.Agent) string {
			p := `
- Deliverables you create (documents and the like) go to a human review queue; nothing is filed or sent until a human approves. Say so honestly.
- Name the deliverable ids you created in your complete_task summary.`
			if len(a.ActionConnectorIDs) > 0 {
				p += `
- If create_deliverable offers an action, pick where the item goes; a human still approves it.`
			}
			return p
		}})
	for _, t := range tools {
		crew.RegisterTool(t)
	}
	crew.RegisterBrief(brief)
}

const createDescription = "Create a deliverable (default kind: document, a Markdown text) and send it to the human review queue. It is NOT acted on until a human approves."

// createProps are create_deliverable's arguments; createForAgent adds "action" for an agent with
// action connectors.
func createProps() map[string]any {
	return map[string]any{
		"kind":    crew.Str("Deliverable kind (default document)"),
		"title":   crew.Str("Short title for the reviewer"),
		"payload": map[string]any{"type": "object", "description": "The deliverable's content as the kind expects it; for a document: {\"content\": \"...markdown...\", \"summary\": \"optional\"}"},
		"draft":   map[string]any{"type": "boolean", "description": "Keep it as a draft instead of submitting it for review (default false)"},
	}
}

var tools = []crew.ToolSpec{
	{Name: "create_deliverable", Capability: "deliverables", Description: createDescription,
		Schema: crew.Obj(createProps(), "title", "payload"), ForAgent: createForAgent, Run: toolCreate},
	{Name: "list_deliverables", Capability: "deliverables",
		Description: "List recent deliverables with their review status and the start of each (get_deliverable reads one in full).",
		Schema: crew.Obj(map[string]any{"status": crew.Str("Optional status filter, e.g. PENDING_REVIEW"), "kind": crew.Str("Optional kind filter"),
			"limit": crew.Integer("Max items (default 10)")}), Run: toolList},
	{Name: "get_deliverable", Capability: "deliverables",
		Description: fmt.Sprintf("Read a deliverable: its title, status, review note, outcome and content (list_deliverables shows only the start). "+
			"Returns up to %d characters of the content from offset (default 0) and says how many it has in all; call again with a "+
			"larger offset for the rest.", crew.PageChars),
		Schema: crew.Obj(map[string]any{"deliverable_id": crew.Str("Deliverable ID"),
			"offset": crew.Integer("First character of the content to return (default 0)")}, "deliverable_id"),
		Run: toolGet},
	{Name: "revise_deliverable", Capability: "deliverables",
		Description: "Revise a deliverable that is still DRAFT or PENDING_REVIEW.",
		Schema: crew.Obj(map[string]any{
			"deliverable_id": crew.Str("Deliverable ID"), "title": crew.Str("New title"),
			"payload": map[string]any{"type": "object", "description": "The full new payload (replaces the old one)"},
			"note":    crew.Str("Why you changed it"),
		}, "deliverable_id"), Run: toolRevise},
}

// agentActions are the action connectors the agent's deliverables may go to: those of its list that
// still exist, are active and are actions, in its order.
func agentActions(ctx context.Context, st store.Backend, a *store.Agent) []*store.Connector {
	var out []*store.Connector
	for _, id := range a.ActionConnectorIDs {
		c, err := st.GetConnector(ctx, id)
		if err != nil || !c.IsActive || c.Kind != connector.KindAction {
			continue
		}
		out = append(out, c)
	}
	return out
}

// actionNames are the distinct names of actions, in order.
func actionNames(actions []*store.Connector) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range actions {
		if k := strings.ToLower(strings.TrimSpace(c.Name)); !seen[k] {
			seen[k] = true
			out = append(out, c.Name)
		}
	}
	return out
}

// createForAgent offers the agent's action connectors by name as create_deliverable's "action",
// each with what it is for.
func createForAgent(ctx context.Context, d crew.Deps, a *store.Agent) (string, map[string]any) {
	actions := agentActions(ctx, d.Store, a)
	if len(actions) == 0 {
		return "", nil
	}
	var b strings.Builder
	b.WriteString(createDescription + " Actions it can go to once approved:")
	for _, c := range actions {
		cfg := connector.Config(c.Config)
		about := cfg.String("description")
		if about == "" {
			about = "any kind"
			if kinds := cfg.StringList("kinds"); len(kinds) > 0 {
				about = "kinds: " + strings.Join(kinds, ", ")
			}
		}
		fmt.Fprintf(&b, "\n- %s: %s", c.Name, about)
	}
	help := "Optional. Where it goes once a human approves it; leave it out to let the reviewer choose."
	if len(actions) == 1 {
		help = fmt.Sprintf("Optional. Where the deliverable goes once a human approves it. Default: %s.", actions[0].Name)
	}
	if ids := builtInKindIDs(); len(ids) > 0 {
		help += " Ignored for kinds that publish by their own step: " + strings.Join(ids, ", ") + "."
	}
	props := createProps()
	props["action"] = map[string]any{"type": "string", "enum": actionNames(actions), "description": help}
	return b.String(), crew.Obj(props, "title", "payload")
}

// builtInKindIDs are the kinds that act by themselves, so a deliverable of theirs takes no action.
func builtInKindIDs() []string {
	var ids []string
	for _, k := range Kinds() {
		if k.BuiltIn {
			ids = append(ids, k.ID)
		}
	}
	return ids
}

// pickAction is the action connector a new deliverable is preset to: the one named, else the agent's
// only one, else none (the reviewer chooses).
func pickAction(actions []*store.Connector, name string) (*store.Connector, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		if len(actions) == 1 {
			return actions[0], nil
		}
		return nil, nil
	}
	var found []*store.Connector
	for _, c := range actions {
		if strings.EqualFold(strings.TrimSpace(c.Name), name) {
			found = append(found, c)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return nil, fmt.Errorf("action %q matches more than one connector; ask a human to rename them", name)
	case len(actions) == 0:
		return nil, fmt.Errorf("unknown action %q: this agent has no action connectors", name)
	}
	return nil, fmt.Errorf("unknown action %q; choose one of: %s", name, strings.Join(actionNames(actions), ", "))
}

func toolCreate(ctx context.Context, r *crew.Run, raw json.RawMessage) (string, error) {
	var a struct {
		Kind    string          `json:"kind"`
		Title   string          `json:"title"`
		Payload json.RawMessage `json:"payload"`
		Draft   bool            `json:"draft"`
		Action  string          `json:"action"`
	}
	if err := crew.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	if r.Count("deliverables") >= maxPerRun {
		return "", fmt.Errorf("deliverable limit reached (%d per run)", maxPerRun)
	}
	if strings.TrimSpace(a.Kind) == "" {
		a.Kind = DocumentKind
	}
	if strings.TrimSpace(a.Title) == "" {
		return "", errors.New("title is required")
	}
	taskID := r.Task.ID
	n := New{TaskID: &taskID, Kind: a.Kind, Title: a.Title, Payload: a.Payload}
	// A built-in kind is published by its own step on approval, never through an action connector.
	if k, ok := KindByID(strings.TrimSpace(a.Kind)); ok && k.BuiltIn {
		goes := fmt.Sprintf(" Once approved, kind %s is published by its own step, not through an action.", k.ID)
		if name := strings.TrimSpace(a.Action); name != "" {
			goes += fmt.Sprintf(" Ignored action %q.", name)
		}
		return create(ctx, r, n, a.Draft, goes)
	}
	actions := agentActions(ctx, r.Store, r.Agent)
	action, err := pickAction(actions, a.Action)
	if err != nil {
		return "", err
	}
	goes := ""
	switch {
	case action != nil:
		n.ActionConnectorID = &action.ID
		goes = fmt.Sprintf(" Once approved it goes to %s.", action.Name)
	case len(actions) > 1:
		goes = " The reviewer chooses where it goes."
	}
	return create(ctx, r, n, a.Draft, goes)
}

// create stores the agent's new deliverable and replies with goes, where it goes once approved.
func create(ctx context.Context, r *crew.Run, n New, draft bool, goes string) (string, error) {
	d, err := NewStore(r.Store).Create(ctx, n, ActorAgent, !draft)
	if err != nil {
		return "", err
	}
	r.Inc("deliverables")
	r.Broker.Publish(d.OrgID, "deliverable.updated", map[string]any{"id": d.ID, "status": d.Status})
	if d.Status == StatusDraft {
		return fmt.Sprintf("Deliverable %s (%s) saved as a draft.%s", d.ID, d.Kind, goes), nil
	}
	return fmt.Sprintf("Deliverable %s (%s) created and queued for human review (not acted on).%s", d.ID, d.Kind, goes), nil
}

func inOrg(ctx context.Context, r *crew.Run, id uuid.UUID) (*Deliverable, error) {
	d, err := NewStore(r.Store).Get(ctx, id)
	if err == nil && d.OrgID != r.Task.OrgID {
		err = domain.ErrNotFound
	}
	return d, err
}

func toolList(ctx context.Context, r *crew.Run, raw json.RawMessage) (string, error) {
	var a struct {
		Status string
		Kind   string
		Limit  int
	}
	if err := crew.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	f := Filter{OrgID: &r.Task.OrgID, Kind: strings.TrimSpace(a.Kind), Limit: a.Limit}
	if f.Limit <= 0 || f.Limit > 30 {
		f.Limit = 10
	}
	if st := Status(strings.ToUpper(strings.TrimSpace(a.Status))); st != "" {
		if !st.Valid() {
			return "", fmt.Errorf("unknown status %q", a.Status)
		}
		f.Statuses = []Status{st}
	}
	items, _, err := NewStore(r.Store).List(ctx, f)
	if err != nil {
		return "", err
	}
	type row struct {
		ID      uuid.UUID `json:"id"`
		Kind    string    `json:"kind"`
		Status  Status    `json:"status"`
		Title   string    `json:"title"`
		Excerpt string    `json:"excerpt"`
	}
	out := []row{}
	for _, d := range items {
		body, _ := readable(d)
		out = append(out, row{d.ID, d.Kind, d.Status, d.Title, textutil.Clip(body, 240)})
	}
	return crew.JSONResult(out)
}

// readable is the text an agent reads of a deliverable: a document's Markdown and summary, any other
// kind's payload.
func readable(d *Deliverable) (body, summary string) {
	if d.Kind == DocumentKind {
		if doc, err := DecodeDocument(d.Payload); err == nil {
			return doc.Content, doc.Summary
		}
	}
	return string(d.Payload), ""
}

func toolGet(ctx context.Context, r *crew.Run, raw json.RawMessage) (string, error) {
	var a struct {
		DeliverableID string `json:"deliverable_id"`
		Offset        int    `json:"offset"`
	}
	if err := crew.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	id, err := uuid.Parse(strings.TrimSpace(a.DeliverableID))
	if err != nil {
		return "", errors.New("deliverable_id must be a UUID")
	}
	d, err := inOrg(ctx, r, id)
	if err != nil {
		return "", err
	}
	body, summary := readable(d)
	var b strings.Builder
	fmt.Fprintf(&b, "Deliverable %s [%s] %s, version %d: %s\n", d.ID, d.Status, d.Kind, d.Version, d.Title)
	if d.ReviewNote != "" {
		fmt.Fprintf(&b, "Review note: %s\n", d.ReviewNote)
	}
	if d.ErrorMessage != "" {
		fmt.Fprintf(&b, "Error: %s\n", d.ErrorMessage)
	}
	if len(d.Result) > 0 && string(d.Result) != "null" && string(d.Result) != "{}" {
		fmt.Fprintf(&b, "Result: %s\n", d.Result)
	}
	if summary != "" {
		fmt.Fprintf(&b, "Summary: %s\n", summary)
	}
	b.WriteString("Content: ")
	return crew.PageText(b.String(), []byte(body), a.Offset, 0, "get_deliverable", "the content")
}

func toolRevise(ctx context.Context, r *crew.Run, raw json.RawMessage) (string, error) {
	var a struct {
		DeliverableID string          `json:"deliverable_id"`
		Title         *string         `json:"title"`
		Payload       json.RawMessage `json:"payload"`
		Note          string          `json:"note"`
	}
	if err := crew.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	id, err := uuid.Parse(strings.TrimSpace(a.DeliverableID))
	if err != nil {
		return "", errors.New("deliverable_id must be a UUID")
	}
	cur, err := inOrg(ctx, r, id)
	if err != nil {
		return "", err
	}
	if !cur.Status.Editable() {
		return "", fmt.Errorf("deliverable is %s and can no longer be edited", cur.Status)
	}
	note := fmt.Sprintf("revised by @%s", r.Agent.Slug)
	if a.Note != "" {
		note += ": " + a.Note
	}
	d, err := NewStore(r.Store).Update(ctx, id, cur.Version, Patch{Title: a.Title, Payload: a.Payload}, ActorAgent, note)
	if err != nil {
		return "", err
	}
	r.Broker.Publish(d.OrgID, "deliverable.updated", map[string]any{"id": d.ID, "status": d.Status})
	return "Deliverable revised.", nil
}

// brief tells the agent which deliverables this task already has.
func brief(ctx context.Context, d crew.Deps, task *store.Task) string {
	var b strings.Builder
	if refs, err := NewStore(d.Store).ForTask(ctx, task.ID); err == nil && len(refs) > 0 {
		b.WriteString("\n## Deliverables created for this task\n")
		for _, ref := range refs {
			fmt.Fprintf(&b, "- %s [%s] %s: %s\n", ref.ID, ref.Status, ref.Kind, ref.Title)
		}
	}
	return b.String()
}
