package deliverable

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/connector"
	"github.com/j75689/cueflow/internal/crew"
	"github.com/j75689/cueflow/internal/domain"
	"github.com/j75689/cueflow/internal/store"
)

// connStore is a backend that only knows connectors.
type connStore struct {
	store.Backend
	conns map[uuid.UUID]*store.Connector
}

func (s connStore) GetConnector(_ context.Context, id uuid.UUID) (*store.Connector, error) {
	if c, ok := s.conns[id]; ok {
		return c, nil
	}
	return nil, domain.ErrNotFound
}

func TestCreateDeliverableActions(t *testing.T) {
	ctx := context.Background()
	st := connStore{conns: map[uuid.UUID]*store.Connector{}}
	add := func(name string, kind connector.Kind, active bool, cfg map[string]any) uuid.UUID {
		c := &store.Connector{ID: uuid.New(), Name: name, Kind: kind, IsActive: active, Config: cfg}
		st.conns[c.ID] = c
		return c.ID
	}
	wiki := add("Wiki", connector.KindAction, true, map[string]any{"description": "Product A docs"})
	tickets := add("Tickets", connector.KindAction, true, map[string]any{"kinds": []any{"issue"}})
	off := add("Old wiki", connector.KindAction, false, nil)
	tools := add("Tools", connector.KindTools, true, nil)
	gone := uuid.New()
	deps := crew.Deps{Store: st}
	enum := func(schema map[string]any) []string {
		p, _ := schema["properties"].(map[string]any)["action"].(map[string]any)
		if p == nil {
			return nil
		}
		return p["enum"].([]string)
	}

	// No usable action connector: the shared schema, no "action".
	if _, schema := createForAgent(ctx, deps, &store.Agent{ActionConnectorIDs: []uuid.UUID{off, tools, gone}}); schema != nil {
		t.Fatalf("schema without usable actions: %v", schema)
	}

	// One: offered with its description and as the default.
	desc, schema := createForAgent(ctx, deps, &store.Agent{ActionConnectorIDs: []uuid.UUID{off, wiki}})
	if !slices.Equal(enum(schema), []string{"Wiki"}) || !strings.Contains(desc, "- Wiki: Product A docs") ||
		!strings.Contains(schema["properties"].(map[string]any)["action"].(map[string]any)["description"].(string), "Default: Wiki.") {
		t.Fatalf("one action: %q %v", desc, schema)
	}

	// Several: all of them, in the agent's order; one without a description shows its kinds.
	desc, schema = createForAgent(ctx, deps, &store.Agent{ActionConnectorIDs: []uuid.UUID{tickets, wiki}})
	if !slices.Equal(enum(schema), []string{"Tickets", "Wiki"}) || !strings.Contains(desc, "- Tickets: kinds: issue") ||
		!strings.Contains(schema["properties"].(map[string]any)["action"].(map[string]any)["description"].(string), "let the reviewer choose") {
		t.Fatalf("two actions: %q %v", desc, schema)
	}

	actions := agentActions(ctx, st, &store.Agent{ActionConnectorIDs: []uuid.UUID{tickets, off, wiki}})
	for _, c := range []struct {
		actions []*store.Connector
		name    string
		want    string // connector name, "" = none
		err     string
	}{
		{actions[1:], "", "Wiki", ""},
		{actions, "", "", ""},
		{actions, " wiki ", "Wiki", ""},
		{actions, "Old wiki", "", `unknown action "Old wiki"; choose one of: Tickets, Wiki`},
		{nil, "Wiki", "", `unknown action "Wiki": this agent has no action connectors`},
		{nil, "", "", ""},
		{append(actions, &store.Connector{Name: "WIKI"}), "Wiki", "", `action "Wiki" matches more than one connector`},
	} {
		got, err := pickAction(c.actions, c.name)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("pickAction(%q) error = %v, want %q", c.name, err, c.err)
			}
			continue
		}
		if err != nil || (got == nil) != (c.want == "") || (got != nil && got.Name != c.want) {
			t.Errorf("pickAction(%q) = %+v, %v; want %q", c.name, got, err, c.want)
		}
	}
	if names := actionNames(append(actions, &store.Connector{Name: "wiki"})); !slices.Equal(names, []string{"Tickets", "Wiki"}) {
		t.Errorf("actionNames = %v", names)
	}
}
