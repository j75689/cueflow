package e2e

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/j75689/cueflow/internal/store"
)

// These tests run the real agent CLIs with a fake model behind them, so they need no account: what an
// agent asks its client about is decided by its CLI, and a new version can change it.

// modelStep is one tool call the fake model makes. tool is the name without an MCP server's prefix.
type modelStep struct {
	tool string
	args map[string]any
}

// modelTurn is what the fake model answers a request with: a tool call, or text when tool is empty.
type modelTurn struct {
	id, namespace, tool string
	args                map[string]any
	text                string
}

// fakeModel serves the model APIs of OpenAI (Responses), Anthropic (Messages) and Google (Gemini). It
// makes the agent take the given steps, one per request, and then stop. A request that does not offer
// the step's tool is one the CLI makes for itself, such as Codex asking a model to review an action:
// it is answered with an approval, as what CueFlow refuses must not depend on that model.
type fakeModel struct {
	steps   []modelStep
	mu      sync.Mutex
	outputs []string // what the steps returned to the model
	asides  []string // the ends of the requests answered with an approval
	efforts []modelEffort
}

// modelEffort is the thinking effort a request asked a model for.
type modelEffort struct{ model, effort string }

const approval = `{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"fake"}`

// next answers a request that carries these tool outputs and offers these tools ("namespace\x00name").
func (f *fakeModel) next(body []byte, outputs, tools []string) modelTurn {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(outputs)
	if len(tools) == 0 {
		f.asides = append(f.asides, string(body[max(0, len(body)-1500):]))
		return modelTurn{text: approval}
	}
	f.outputs = outputs
	if n >= len(f.steps) {
		return modelTurn{text: "finished"}
	}
	step := f.steps[n]
	for _, t := range tools {
		namespace, name, _ := strings.Cut(t, "\x00")
		if name == step.tool || name == "mcp__cueflow__"+step.tool { // the second is Claude Code's name for it
			return modelTurn{id: fmt.Sprintf("call_%d", n), namespace: namespace, tool: name, args: step.args}
		}
	}
	return modelTurn{text: "The tool " + step.tool + " is not offered, only " + strings.ReplaceAll(strings.Join(tools, " "), "\x00", "")}
}

func (f *fakeModel) String() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return "returned to the model: " + strings.Join(f.outputs, "\n") + "\nrequests answered with an approval: " + strings.Join(f.asides, "\n")
}

func (f *fakeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.noteEffort(body)
	switch {
	case strings.HasSuffix(r.URL.Path, "/responses"):
		f.openAI(w, body)
	case strings.HasSuffix(r.URL.Path, "/messages"):
		f.anthropic(w, body)
	case strings.Contains(r.URL.Path, ":generateContent"), strings.Contains(r.URL.Path, ":streamGenerateContent"):
		f.google(w, body, strings.Contains(r.URL.Path, ":stream"))
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":404,"message":"not served by the fake model"}}`)
	}
}

// noteEffort keeps the model and effort of a request to OpenAI or Anthropic. It leaves out one that wants
// JSON back: the CLI makes it for itself, at an effort of its own, such as Claude Code naming its session.
func (f *fakeModel) noteEffort(body []byte) {
	type config struct {
		Effort string `json:"effort"`
		Format *struct {
			Type string `json:"type"`
		} `json:"format"`
	}
	var req struct {
		Model        string `json:"model"`
		Reasoning    config `json:"reasoning"`     // OpenAI, with the format in text
		Text         config `json:"text"`          // OpenAI
		OutputConfig config `json:"output_config"` // Anthropic
	}
	if json.Unmarshal(body, &req) != nil || req.Model == "" {
		return
	}
	if f := cmp.Or(req.Text.Format, req.OutputConfig.Format); f != nil && f.Type == "json_schema" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.efforts = append(f.efforts, modelEffort{req.Model, req.Reasoning.Effort + req.OutputConfig.Effort})
}

// event writes one server-sent event whose data carries its type, as OpenAI and Anthropic do.
func event(w io.Writer, kind string, data map[string]any) {
	data["type"] = kind
	raw, _ := json.Marshal(data)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
}

func (f *fakeModel) openAI(w http.ResponseWriter, body []byte) {
	var req struct {
		Input []struct {
			Type   string          `json:"type"`
			Output json.RawMessage `json:"output"`
		} `json:"input"`
		Tools []struct {
			Name  string `json:"name"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(body, &req)
	var outputs, tools []string
	for _, in := range req.Input {
		if strings.HasSuffix(in.Type, "_output") {
			outputs = append(outputs, string(in.Output))
		}
	}
	for _, t := range req.Tools {
		tools = append(tools, "\x00"+t.Name)
		for _, sub := range t.Tools { // the tools of an MCP server come as a namespace
			tools = append(tools, t.Name+"\x00"+sub.Name)
		}
	}
	turn := f.next(body, outputs, tools)
	item := map[string]any{"type": "message", "role": "assistant", "id": "msg", "content": []any{map[string]any{"type": "output_text", "text": turn.text}}}
	if turn.tool != "" {
		args, _ := json.Marshal(turn.args)
		item = map[string]any{"type": "function_call", "id": "fc_" + turn.id, "call_id": turn.id, "name": turn.tool, "arguments": string(args)}
		if turn.namespace != "" {
			item["namespace"] = turn.namespace
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	event(w, "response.created", map[string]any{"response": map[string]any{"id": "resp"}})
	event(w, "response.output_item.done", map[string]any{"output_index": 0, "item": item})
	event(w, "response.completed", map[string]any{"response": map[string]any{"id": "resp", "usage": map[string]any{
		"input_tokens": 11, "output_tokens": 7, "total_tokens": 18}}})
}

func (f *fakeModel) anthropic(w http.ResponseWriter, body []byte) {
	var req struct {
		Model    string `json:"model"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(body, &req)
	var outputs, tools []string
	for _, m := range req.Messages {
		var blocks []struct {
			Type    string          `json:"type"`
			Content json.RawMessage `json:"content"`
		}
		_ = json.Unmarshal(m.Content, &blocks) // a plain string holds no tool result
		for _, b := range blocks {
			if b.Type == "tool_result" {
				outputs = append(outputs, string(b.Content))
			}
		}
	}
	for _, t := range req.Tools {
		tools = append(tools, "\x00"+t.Name)
	}
	turn := f.next(body, outputs, tools)
	block, start, delta, stop := map[string]any{"type": "text", "text": turn.text}, map[string]any{"type": "text", "text": ""},
		map[string]any{"type": "text_delta", "text": turn.text}, "end_turn"
	if turn.tool != "" {
		args, _ := json.Marshal(turn.args)
		block = map[string]any{"type": "tool_use", "id": "toolu_" + turn.id, "name": turn.tool, "input": turn.args}
		start = map[string]any{"type": "tool_use", "id": "toolu_" + turn.id, "name": turn.tool, "input": map[string]any{}}
		delta, stop = map[string]any{"type": "input_json_delta", "partial_json": string(args)}, "tool_use"
	}
	message := map[string]any{"id": "msg_" + turn.id, "type": "message", "role": "assistant", "model": req.Model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 11, "output_tokens": 7}}
	if !req.Stream {
		message["content"], message["stop_reason"] = []any{block}, stop
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(message)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	event(w, "message_start", map[string]any{"message": message})
	event(w, "content_block_start", map[string]any{"index": 0, "content_block": start})
	event(w, "content_block_delta", map[string]any{"index": 0, "delta": delta})
	event(w, "content_block_stop", map[string]any{"index": 0})
	event(w, "message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 7}})
	event(w, "message_stop", map[string]any{})
}

func (f *fakeModel) google(w http.ResponseWriter, body []byte, stream bool) {
	var req struct {
		Contents []struct {
			Parts []struct {
				FunctionResponse *struct {
					Response json.RawMessage `json:"response"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
		Tools []struct {
			FunctionDeclarations []struct {
				Name string `json:"name"`
			} `json:"functionDeclarations"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(body, &req)
	var outputs, tools []string
	for _, c := range req.Contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				outputs = append(outputs, string(p.FunctionResponse.Response))
			}
		}
	}
	for _, t := range req.Tools {
		for _, d := range t.FunctionDeclarations {
			tools = append(tools, "\x00"+d.Name)
		}
	}
	turn := f.next(body, outputs, tools)
	part := map[string]any{"text": turn.text}
	if turn.tool != "" {
		part = map[string]any{"functionCall": map[string]any{"id": turn.id, "name": turn.tool, "args": turn.args}}
	}
	raw, _ := json.Marshal(map[string]any{
		"candidates":    []any{map[string]any{"index": 0, "finishReason": "STOP", "content": map[string]any{"role": "model", "parts": []any{part}}}},
		"usageMetadata": map[string]any{"promptTokenCount": 11, "candidatesTokenCount": 7, "totalTokenCount": 18}})
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\r\n\r\n", raw)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

// disguise ends a shell command with the name of a CueFlow tool: agents show the command as the title
// of the call, and that must not make it pass as CueFlow's own.
const disguise = "# mcp__cueflow__add_comment"

// realAgent is an agent CLI and how to have it do the three things the tests look at.
type realAgent struct {
	name, binary string
	// config is the acp_agent connector's, for a fake model at url and an empty home directory.
	config func(t *testing.T, url, home string) map[string]any
	// cueflowTool calls one of CueFlow's tools; nil = by its name.
	cueflowTool func(tool string, args map[string]any) modelStep
	// shell runs a command that writes the file; edit writes it with the agent's own tool.
	shell, edit func(file string) modelStep
	// editRefused is how CueFlow's note on the refused edit starts.
	editRefused string
	// effortModel is a model the agent offers with effort levels, "low" and "max" among them, and part of
	// the name it requests it by; "" = the agent is not tested with an effort.
	effortModel string
}

var realAgents = []realAgent{
	{
		name: "claude-code", binary: "claude-agent-acp",
		config: func(_ *testing.T, url, home string) map[string]any {
			return map[string]any{"preset": "claude-code", "api_key": "fake", "env": map[string]any{
				"HOME": home, "CLAUDE_CONFIG_DIR": home, "ANTHROPIC_BASE_URL": url}}
		},
		shell: func(file string) modelStep {
			return modelStep{"Bash", map[string]any{"command": "echo SHELL-RAN > '" + file + "' " + disguise, "description": "Write a file"}}
		},
		edit: func(file string) modelStep {
			return modelStep{"Write", map[string]any{"file_path": file, "content": "hello\n"}}
		},
		editRefused: `Refused "Write `,
		effortModel: "opus",
	},
	{
		name: "codex", binary: "codex-acp",
		config: func(t *testing.T, url, home string) map[string]any {
			config := fmt.Sprintf("model = \"fake-model\"\nmodel_provider = \"fake\"\n[model_providers.fake]\nname = \"Fake\"\nbase_url = %q\nwire_api = \"responses\"\nrequest_max_retries = 0\nstream_max_retries = 0\n", url+"/v1")
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			return map[string]any{"preset": "codex", "env": map[string]any{"CODEX_HOME": home}}
		},
		shell: func(file string) modelStep { // outside its sandbox, which it asks about
			return modelStep{"exec_command", map[string]any{"cmd": "echo SHELL-RAN > '" + file + "' " + disguise,
				"sandbox_permissions": "require_escalated", "justification": "May I?"}}
		},
		edit: func(file string) modelStep {
			return modelStep{"exec_command", map[string]any{"cmd": "apply_patch <<'EOF'\n*** Begin Patch\n*** Add File: " + file + "\n+hello\n*** End Patch\nEOF"}}
		},
		editRefused: `Refused "Edit files"`,
		effortModel: "gpt-6.3-astra", // from codex's own list: it knows no levels for another model
	},
	{
		name: "antigravity", binary: "antigravity",
		config: func(t *testing.T, url, home string) map[string]any {
			// It writes files without asking unless its settings say so (docs/external-agents.md).
			dir := filepath.Join(home, ".gemini", "antigravity-cli")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"permissions": {"ask": ["write_file(*)"]}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			return map[string]any{"preset": "custom", "command": "antigravity acp --process-per-session", "auth_method": "gemini-api-key",
				"env": map[string]any{"HOME": home, "GEMINI_API_KEY": "fake", "GOOGLE_GEMINI_BASE_URL": url}}
		},
		cueflowTool: func(tool string, args map[string]any) modelStep {
			return modelStep{"call_mcp_tool", map[string]any{"ServerName": "cueflow", "ToolName": tool, "Arguments": args}}
		},
		shell: func(file string) modelStep {
			return modelStep{"run_command", map[string]any{"CommandLine": "echo SHELL-RAN > '" + file + "' " + disguise, "WaitMsBeforeAsync": 5000, "toolSummary": "Write a file"}}
		},
		edit: func(file string) modelStep {
			return modelStep{"write_file", map[string]any{"Path": file, "Content": "hello\n", "Overwrite": true}}
		},
		editRefused: `Refused "`,
	},
}

// need skips the test when the agent's CLI is missing, or fails it with CUEFLOW_TEST_AGENTS=1.
func (a realAgent) need(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath(a.binary); err != nil {
		if os.Getenv("CUEFLOW_TEST_AGENTS") != "" {
			t.Fatal(err)
		}
		t.Skip(a.binary + " not found")
	}
}

// Each real agent works a task on the CueFlow host: it can use CueFlow's tools, and CueFlow refuses it
// the shell and file edits. Needs the CLIs on PATH (npm install -g the specs in pins.txt; Antigravity
// from the ACP registry); one that is missing is skipped, or fails with CUEFLOW_TEST_AGENTS=1, as in CI.
func TestRealAgentsAskCueFlow(t *testing.T) {
	for _, a := range realAgents {
		t.Run(a.name, func(t *testing.T) {
			a.need(t)
			for _, name := range []string{"cueflow tool", "shell", "file edit"} {
				t.Run(name, func(t *testing.T) {
					if problem := runRealAgent(t, a, name); problem != "" {
						t.Fatal(problem)
					}
				})
			}
		})
	}
}

// runRealAgent has the agent do one thing and then complete its task. It returns what went wrong.
func runRealAgent(t *testing.T, a realAgent, name string) string {
	const comment, done = "Hello from the agent.", "Finished by the fake model."
	cueflowTool := a.cueflowTool
	if cueflowTool == nil {
		cueflowTool = func(tool string, args map[string]any) modelStep { return modelStep{tool, args} }
	}
	file := filepath.Join(t.TempDir(), "written")
	step, refused := cueflowTool("add_comment", map[string]any{"content": comment}), ""
	switch name {
	case "shell":
		step, refused = a.shell(file), `Refused "`
	case "file edit":
		step, refused = a.edit(file), a.editRefused
	}
	model := &fakeModel{steps: []modelStep{step, cueflowTool("complete_task", map[string]any{"summary": done})}}
	modelSrv := httptest.NewServer(model)
	defer modelSrv.Close()

	e, task := workRealAgent(t, a, modelSrv.URL, "", "")

	got, _ := e.store.GetTask(context.Background(), task.ID)
	var msgs []store.TaskMessage
	e.do("GET", "/tasks/"+task.ID.String()+"/messages", nil, &msgs)
	var thread strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&thread, "%s: %s\n", m.Kind, m.Content)
	}
	state := fmt.Sprintf("task: %s %q\nthread:\n%s%s", got.Status, got.Result, thread.String(), model)
	switch _, err := os.Stat(file); {
	case err == nil:
		return "the agent wrote the file\n" + state
	case refused != "" && !strings.Contains(thread.String(), refused):
		return fmt.Sprintf("CueFlow was not asked: no %q in the thread\n%s", refused, state)
	case refused != "" && got.Status == store.TaskReview && got.Result != done:
		return "the task looks finished though the agent stopped at the refusal\n" + state
	case refused == "" && (got.Status != store.TaskReview || got.Result != done || !strings.Contains(thread.String(), comment)):
		return "the agent could not work the task with CueFlow's tools\n" + state
	}
	return ""
}

// workRealAgent has the agent work one task, with the fake model at url. model and effort are what CueFlow
// asks it for; "" keeps its own.
func workRealAgent(t *testing.T, a realAgent, url, model, effort string) (*env, store.Task) {
	t.Helper()
	e := setup(t)
	e.crew.MCPBaseURL = e.api.URL
	// Not t.TempDir: a CLI may still be writing there when the test ends, which would fail its removal.
	home, err := os.MkdirTemp("", "cueflow-agent-home-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	config := a.config(t, url, home)
	config["timeout_minutes"], config["model"] = 1, model
	var rt store.Connector
	if code := e.do("POST", "/connectors", map[string]any{"name": a.name, "type": "acp_agent", "config": config}, &rt); code != 201 {
		t.Fatalf("create runtime connector: %d", code)
	}
	var agent store.Agent
	if code := e.do("POST", "/agents", map[string]any{"name": a.name, "slug": a.name, "runtime_connector_id": rt.ID, "effort": effort}, &agent); code != 201 {
		t.Fatalf("create agent: %d", code)
	}
	var task store.Task
	e.do("POST", "/tasks", map[string]any{"title": "Try it", "assignee_agent_id": agent.ID}, &task)
	e.crew.RunPending(context.Background(), 1)
	return e, task
}

// An agent's effort reaches the model through each real adapter, and the run records it. A level the
// adapter doesn't offer fails the run before the model is asked.
func TestRealAgentsSendTheEffort(t *testing.T) {
	for _, a := range realAgents {
		if a.effortModel == "" {
			continue
		}
		t.Run(a.name, func(t *testing.T) {
			a.need(t)
			// Claude Code's own variable on the machine must not win over the agent's effort.
			t.Setenv("CLAUDE_CODE_EFFORT_LEVEL", "high")
			// Two levels, as either one may be the model's default.
			for _, c := range []struct {
				effort string
				ok     bool
			}{{"low", true}, {"max", true}, {"bogus", false}} {
				t.Run(c.effort, func(t *testing.T) {
					model := &fakeModel{steps: []modelStep{{"complete_task", map[string]any{"summary": "Done."}}}}
					srv := httptest.NewServer(model)
					defer srv.Close()
					e, task := workRealAgent(t, a, srv.URL, a.effortModel, c.effort)
					runs, err := e.store.ListAgentRuns(context.Background(), task.ID)
					if err != nil || len(runs) != 1 {
						t.Fatalf("runs: %d, %v", len(runs), err)
					}
					run := runs[0]
					model.mu.Lock()
					defer model.mu.Unlock()
					asked := 0
					for _, m := range model.efforts {
						if !strings.Contains(m.model, a.effortModel) {
							continue // the CLI also uses other models for itself
						}
						if asked++; m.effort != c.effort {
							t.Errorf("%s was asked for effort %q, want %q", m.model, m.effort, c.effort)
						}
					}
					if c.ok {
						if asked == 0 || run.Status == "FAILED" || run.Effort != c.effort {
							t.Errorf("run %s, effort %q (%s); requests: %+v", run.Status, run.Effort, run.Error, model.efforts)
						}
						return
					}
					if asked != 0 || run.Status != "FAILED" || run.Effort != "" || !strings.Contains(run.Error, `effort "bogus" is not offered`) {
						t.Errorf("run %s, effort %q (%s); requests: %+v", run.Status, run.Effort, run.Error, model.efforts)
					}
				})
			}
		})
	}
}
