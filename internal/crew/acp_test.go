package crew

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/j75689/cueflow/internal/acpdrive"
	"github.com/j75689/cueflow/internal/store"
)

// CueFlow is a general agent console: the core prompt names no domain. What a capability adds
// (the content module's publishing rules, say) is that module's business and tested there.
func TestSystemPromptIsDomainNeutral(t *testing.T) {
	task := &store.Task{Number: 7}
	coder := &store.Agent{Name: "Dev", Role: "custom", Capabilities: []string{"planning"}}
	got := buildSystemPrompt(coder, task, nil, nil)
	for _, s := range []string{"social media", "review queue", "draft", "post"} {
		if strings.Contains(strings.ToLower(got), s) {
			t.Errorf("the core prompt must not mention %q:\n%s", s, got)
		}
	}
	if !strings.Contains(got, "agent operations console") {
		t.Errorf("the general description is missing:\n%s", got)
	}
}

// A runner that allows the shell swaps acpdrive.ShellRule in the prompt; if the prompt stopped
// containing that exact text the swap would silently do nothing and the agent would still be told
// the shell is unavailable.
func TestPromptHoldsTheShellRule(t *testing.T) {
	if !strings.Contains(acpPrompt, acpdrive.ShellRule) {
		t.Fatal("acpPrompt must contain acpdrive.ShellRule verbatim")
	}
}

// The prompt names exactly the tools the run's MCP server serves, in the order it serves them.
func TestPromptListsServedTools(t *testing.T) {
	ctx := context.Background()
	a := &store.Agent{Name: "R", Capabilities: []string{"research", "planning"}}
	run := (&Crew{}).newMCPRun(ctx, &runEnv{task: &store.Task{}, agent: a}, "tok")
	ct, st := mcp.NewInMemoryTransports()
	if _, err := run.server.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var served []string
	for _, tl := range list.Tools {
		served = append(served, tl.Name)
	}
	note := toolsNote(run)
	listed, _, ok := strings.Cut(strings.TrimPrefix(note, "Tools in this run: "), ". ")
	if !ok || !slices.Contains(served, "web_search") {
		t.Fatalf("served %v, note %q", served, note)
	}
	// The SDK lists tools by name; the note keeps the order they were added in.
	slices.Sort(served)
	got := strings.Split(listed, ", ")
	slices.Sort(got)
	if !slices.Equal(got, served) {
		t.Fatalf("note lists %v, server serves %v", got, served)
	}
}

// The note names a connected server that failed to list its tools, with its tools' prefix, and only then.
func TestToolsNoteNamesDownServers(t *testing.T) {
	run := &mcpRun{tools: []string{"web_search", "complete_task"}, connectorTools: []string{"docs__read"}}
	if note := toolsNote(run); strings.Contains(note, "failed to list") {
		t.Fatalf("no server is down, note %q", note)
	}
	run.downServers = []string{"Notes (notes__)", "Wiki (wiki__)"}
	want := "Tools in this run: web_search, complete_task. " +
		"Tools from connected servers, unavailable if their server fails: docs__read. " +
		"Connected servers that failed to list their tools at run start, whose tools may still be served under these name prefixes: Notes (notes__), Wiki (wiki__); to find them, search the prefix. " +
		"Your client may not have loaded them all; if one is missing, search its exact name before saying so.\n\n"
	if got := toolsNote(run); got != want {
		t.Fatalf("note\n%q\nwant\n%q", got, want)
	}
}
