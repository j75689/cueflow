package e2e

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/j75689/cueflow/internal/store"
)

// Two tool servers whose names reduce to the same tool prefix could be granted to one agent, and
// the second one's tools would be renamed out from under the prefix the prompt names (#180 D4), so
// creating or renaming a tool server into a taken prefix is refused. Unchanged names still save.
func TestToolServerPrefixUnique(t *testing.T) {
	e := setup(t)
	ts := notesServer(t, new(atomic.Int32))
	type reply struct {
		store.Connector
		Error struct{ Code, Message string } `json:"error"`
	}
	create := func(name string) (reply, int) {
		var out reply
		code := e.do("POST", "/connectors", map[string]any{"name": name, "type": "mcp_server",
			"config": map[string]any{"endpoint_url": ts.URL}}, &out)
		return out, code
	}
	update := func(id string, body map[string]any) (reply, int) {
		var out reply
		return out, e.do("PATCH", "/connectors/"+id, body, &out)
	}

	notes, code := create("Notes")
	if code != 201 {
		t.Fatalf("create Notes: %d", code)
	}
	out, code := create("notes!")
	if code != 400 || out.Error.Code != "invalid_argument" || !strings.Contains(out.Error.Message, `"notes__"`) {
		t.Fatalf("create notes!: %d %+v, want 400 naming the prefix notes__", code, out.Error)
	}
	other, code := create("Other notes")
	if code != 201 {
		t.Fatalf("create Other notes: %d", code)
	}
	id := other.ID.String()
	if out, code := update(id, map[string]any{"name": "notes!"}); code != 400 || out.Error.Code != "invalid_argument" {
		t.Fatalf("rename to notes!: %d %+v, want 400", code, out.Error)
	}
	if _, code := update(id, map[string]any{"name": "Other notes", "is_active": false}); code != 200 {
		t.Fatalf("edit with its own name: %d", code)
	}
	if out, code := update(id, map[string]any{"name": "Notes 2"}); code != 200 || out.Name != "Notes 2" {
		t.Fatalf("rename to Notes 2: %d %+v", code, out.Error)
	}

	// A tool server stored before the check with a colliding name still saves while its name stays.
	if _, err := e.db.Update(context.Background(), "connectors", map[string]any{"name": "notes!"}, map[string]any{"id": other.ID}); err != nil {
		t.Fatal(err)
	}
	if _, code := update(id, map[string]any{"name": "notes!", "is_active": true}); code != 200 {
		t.Fatalf("edit colliding server keeping its name: %d", code)
	}
	if _, code := update(id, map[string]any{"is_active": false}); code != 200 {
		t.Fatalf("edit colliding server without a name: %d", code)
	}
	if _, code := update(id, map[string]any{"name": "NOTES"}); code != 400 {
		t.Fatalf("rename colliding server to NOTES: %d, want 400", code)
	}
	if _, code := update(notes.ID.String(), map[string]any{"name": "Notes"}); code != 200 {
		t.Fatalf("edit Notes keeping its name: %d", code)
	}
}
