package acpdrive

import (
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestAllowedTool(t *testing.T) {
	const execute, other = acp.ToolKindExecute, acp.ToolKindOther
	for _, c := range []struct {
		what     string
		call     toolCall
		allowWeb bool
		want     bool
	}{
		// What the agents send for CueFlow's own tools.
		{"claude code", toolCall{"mcp__cueflow__add_comment", "cueflow: add_comment", other, nil}, false, true},
		{"codex", toolCall{"", "cueflow: add_comment", execute, []byte(`{"server":"cueflow","tool":"add_comment","arguments":{}}`)}, false, true},
		{"antigravity", toolCall{"call_mcp_tool", "MCP Tool add_comment", execute, []byte(`{"ServerName":"cueflow","ToolName":"add_comment","Arguments":{}}`)}, false, true},
		{"opencode", toolCall{"cueflow_add_comment", "cueflow_add_comment", other, nil}, false, true},
		{"goose", toolCall{"", "cueflow: web search · acme news; rm -rf x", other, nil}, false, true},
		{"title only", toolCall{"", "mcp__cueflow__complete_task", other, nil}, false, true},
		{"title only, dotted", toolCall{"", "cueflow.create_post_draft", other, nil}, false, true},
		{"title only, underscore", toolCall{"", "cueflow_complete_task", other, nil}, false, true},
		{"title only, words", toolCall{"", "cueflow: add comment", other, nil}, false, true},
		{"title only, connector tool", toolCall{"", "cueflow: notes__find-page", other, nil}, false, true},

		// Other tools whose title, which can be the model's text, looks like one of them.
		{"claude code shell", toolCall{"Bash", "rm -rf x # mcp__cueflow__x", execute, []byte(`{"command":"rm -rf x # mcp__cueflow__x"}`)}, false, false},
		{"claude code shell, exact title", toolCall{"Bash", "cueflow: add_comment", execute, []byte(`{"command":"cueflow: add_comment"}`)}, false, false},
		{"codex shell", toolCall{"", "rm -rf x # mcp__cueflow__x", execute, []byte(`{"command":"rm -rf x # mcp__cueflow__x","cwd":"/w"}`)}, false, false},
		{"codex shell, exact title", toolCall{"", "cueflow: add_comment", execute, []byte(`{"command":"cueflow: add_comment","cwd":"/w"}`)}, false, false},
		{"codex, another server", toolCall{"", "cueflow: add_comment", execute, []byte(`{"server":"files","tool":"add_comment"}`)}, false, false},
		{"antigravity shell", toolCall{"run_command", "MCP Tool add_comment", execute, []byte(`{"CommandLine":"MCP Tool add_comment"}`)}, false, false},
		{"antigravity, another server", toolCall{"call_mcp_tool", "MCP Tool add_comment", execute, []byte(`{"ServerName":"files","ToolName":"add_comment","Arguments":{"ServerName":"cueflow"}}`)}, false, false},
		{"opencode grep", toolCall{"grep", "cueflow_token", acp.ToolKindSearch, nil}, false, false},
		{"opencode web search", toolCall{"websearch", "cueflow: internal launch plan", other, nil}, false, false},
		{"opencode code mode", toolCall{"execute", "cueflow: add comment", other, nil}, false, false},
		{"name starts like a tool", toolCall{"cueflow_x; rm", "cueflow_x", other, nil}, false, false},
		{"goose shell", toolCall{"", "developer: shell · cueflow: add comment", other, nil}, false, false},
		{"title only, searches", toolCall{"", "cueflow_token", acp.ToolKindSearch, nil}, false, false},
		{"title starts like a tool", toolCall{"", "cueflow.x; rm -rf x", other, nil}, false, false},
		{"title has a second line", toolCall{"", "cueflow.x\nrm -rf x", other, nil}, false, false},
		{"title only, executes", toolCall{"", "cueflow_run", execute, nil}, false, false},
		{"title only, edits", toolCall{"", "cueflow_patch", acp.ToolKindEdit, nil}, false, false},
		{"title only, reads", toolCall{"", "cueflow.md", acp.ToolKindRead, nil}, false, false},
		{"lookalike prefix", toolCall{"", "mycueflow_complete_task", other, nil}, false, false},

		{"shell", toolCall{"", "ls -la", execute, nil}, true, false},
		{"file read", toolCall{"", "Running view_file", acp.ToolKindRead, nil}, true, false},
		{"web fetch when allowed", toolCall{"", "fetch https://example.com", acp.ToolKindFetch, nil}, true, true},
		{"web fetch when not allowed", toolCall{"", "fetch https://example.com", acp.ToolKindFetch, nil}, false, false},
		{"thinking", toolCall{"", "thinking", acp.ToolKindThink, nil}, false, true},
	} {
		if got := allowedTool(c.call, c.allowWeb, false); got != c.want {
			t.Errorf("%s: allowedTool = %v, want %v", c.what, got, c.want)
		}
		// A machine whose owner allowed the shell lets the agent use its own tools.
		if !allowedTool(c.call, c.allowWeb, true) {
			t.Errorf("%s: must be allowed when the machine allows the shell", c.what)
		}
	}
}

func TestHostPrompt(t *testing.T) {
	p := "intro\n" + ShellRule + "\nrest"
	if got := hostPrompt(p, false); got != p {
		t.Errorf("without the shell the prompt must not change:\n%s", got)
	}
	got := hostPrompt(p, true)
	if strings.Contains(got, "will be refused") || !strings.Contains(got, ShellRuleAllowed) || !strings.HasSuffix(got, "\nrest") {
		t.Errorf("with the shell the rule must be swapped:\n%s", got)
	}
}

func TestModelSelection(t *testing.T) {
	ungrouped := acp.SessionConfigSelectOptionsUngrouped{
		{Value: "gemini-pro-agent", Name: "Gemini 3.1 Pro (High)"},
		{Value: "gemini-3.7-flash-low", Name: "Gemini 3.7 Flash (Low)"},
	}
	cat := acp.SessionConfigOptionCategoryModel
	mode := acp.SessionConfigOptionCategoryMode
	opts := []acp.SessionConfigOption{
		{Select: &acp.SessionConfigOptionSelect{Id: "mode", Category: &mode}},
		{Select: &acp.SessionConfigOptionSelect{Id: "model", Category: &cat, Options: acp.SessionConfigSelectOptions{Ungrouped: &ungrouped}}},
	}
	id, choices, ok := modelOption(opts)
	if !ok || id != "model" || len(choices) != 2 {
		t.Fatalf("modelOption: %q %v %v", id, choices, ok)
	}
	for want, expect := range map[string]string{
		"gemini-pro-agent":       "gemini-pro-agent",
		"GEMINI-PRO-AGENT":       "gemini-pro-agent",
		"Gemini 3.7 Flash (Low)": "gemini-3.7-flash-low",
	} {
		if got, found := pickModel(choices, want); !found || got != expect {
			t.Errorf("pickModel(%q) = %q, %v; want %q", want, got, found, expect)
		}
	}
	if _, found := pickModel(choices, "gpt-5"); found {
		t.Error("an unknown model must not match")
	}
	if _, _, ok := modelOption([]acp.SessionConfigOption{{Select: &acp.SessionConfigOptionSelect{Id: "mode", Category: &mode}}}); ok {
		t.Error("an agent without a model option must report so")
	}
}
