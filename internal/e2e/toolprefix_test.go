package e2e

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/j75689/cueflow/internal/connector"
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

// The UI leaves names blank, and the default names of stdio servers run through npx share their
// first 20 characters (#277): a later blank-named server gets a numbered default instead of a 400.
func TestBlankToolServerNamesGetFreePrefixes(t *testing.T) {
	e := setup(t)
	create := func(name string, args ...string) (store.Connector, int) {
		var out store.Connector
		code := e.do("POST", "/connectors", map[string]any{"name": name, "type": "mcp_server",
			"config": map[string]any{"transport": "stdio", "command": "npx", "args": args}}, &out)
		return out, code
	}
	want := []string{
		"MCP · npx -y @modelcontextprotocol/server-github",
		"MCP 2 · npx -y @modelcontextprotocol/server-filesystem /a",
		"MCP 3 · npx -y @modelcontextprotocol/server-filesystem /b",
	}
	prefixes := map[string]bool{}
	for i, args := range [][]string{
		{"-y", "@modelcontextprotocol/server-github"},
		{"-y", "@modelcontextprotocol/server-filesystem", "/a"},
		{"-y", "@modelcontextprotocol/server-filesystem", "/b"},
	} {
		c, code := create("", args...)
		if code != 201 || c.Name != want[i] {
			t.Fatalf("create %v: %d %q, want 201 %q", args, code, c.Name, want[i])
		}
		prefixes[connector.ToolPrefix(c.Name)] = true
	}
	if len(prefixes) != 3 {
		t.Fatalf("prefixes %v, want 3 distinct", prefixes)
	}
	// A name the user typed is not renumbered.
	if _, code := create("MCP · npx -y @modelcontextprotocol/other", "-y", "other"); code != 400 {
		t.Fatalf("create typed colliding name: %d, want 400", code)
	}
}

// A default name is stored cut to 64 characters, and the cut can change its tool prefix: the CJK
// run below collapses, so the stored name reduces to "mcp_node_srv" while the full one reaches
// "server.js". The free-prefix check runs on the stored name, numbered or not (QA D5).
func TestBlankToolServerNameCheckedAsStored(t *testing.T) {
	e := setup(t)
	path := "/srv/" + strings.Repeat("工具", 30) + "/server.js"
	var names []string
	prefixes := map[string]bool{}
	for _, port := range []string{"--port=1", "--port=2"} {
		var c store.Connector
		code := e.do("POST", "/connectors", map[string]any{"name": "", "type": "mcp_server",
			"config": map[string]any{"transport": "stdio", "command": "node", "args": []string{path, port}}}, &c)
		if code != 201 {
			t.Fatalf("create %s: %d", port, code)
		}
		names = append(names, c.Name)
		prefixes[connector.ToolPrefix(c.Name)] = true
	}
	if !strings.HasPrefix(names[1], "MCP 2 · node /srv/") || len([]rune(names[1])) != 64 {
		t.Fatalf("second name %q, want a 64-character \"MCP 2 · node /srv/…\"", names[1])
	}
	if len(prefixes) != 2 {
		t.Fatalf("names %q share prefix %v", names, prefixes)
	}
}
