package e2e

import (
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

// codexStep is one tool call the fake model makes.
type codexStep struct {
	tool string
	args map[string]any
}

// fakeResponses is an OpenAI Responses API that makes Codex take the given steps, one per request, and
// then stop. Every other request, such as the one Codex sends to a model that reviews an action for it,
// is answered with an approval: what CueFlow refuses must not depend on that model.
type fakeResponses struct {
	steps   []codexStep
	mu      sync.Mutex
	outputs []string // what the steps returned to the model
}

const fakeCodexModel = "fake-model"

func (f *fakeResponses) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		Model string `json:"model"`
		Input []struct {
			Type   string          `json:"type"`
			Output json.RawMessage `json:"output"`
		} `json:"input"`
		Tools []struct {
			Type  string `json:"type"`
			Name  string `json:"name"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"tools"`
		Text struct {
			Format json.RawMessage `json:"format"`
		} `json:"text"`
	}
	if !strings.HasSuffix(r.URL.Path, "/responses") || json.Unmarshal(body, &req) != nil {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[],"models":[]}`)
		return
	}
	message := func(text string) map[string]any {
		return map[string]any{"type": "message", "role": "assistant", "id": "msg", "content": []any{map[string]any{"type": "output_text", "text": text}}}
	}
	var item map[string]any
	if req.Model != fakeCodexModel || len(req.Text.Format) > 0 {
		item = message(`{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"fake"}`)
	} else {
		var outputs []string
		for _, in := range req.Input {
			if strings.HasSuffix(in.Type, "_output") {
				outputs = append(outputs, string(in.Output))
			}
		}
		f.mu.Lock()
		f.outputs = outputs
		f.mu.Unlock()
		if n := len(outputs); n < len(f.steps) {
			args, _ := json.Marshal(f.steps[n].args)
			item = map[string]any{"type": "function_call", "id": fmt.Sprintf("fc%d", n), "call_id": fmt.Sprintf("call%d", n),
				"name": f.steps[n].tool, "arguments": string(args)}
			for _, group := range req.Tools { // the tools of an MCP server come as a namespace
				for _, t := range group.Tools {
					if t.Name == f.steps[n].tool {
						item["namespace"] = group.Name
					}
				}
			}
		} else {
			item = message("finished")
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, data map[string]any) {
		data["type"] = kind
		raw, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
	}
	send("response.created", map[string]any{"response": map[string]any{"id": "resp"}})
	send("response.output_item.done", map[string]any{"output_index": 0, "item": item})
	send("response.completed", map[string]any{"response": map[string]any{"id": "resp", "usage": map[string]any{
		"input_tokens": 11, "output_tokens": 7, "total_tokens": 18}}})
}

func (f *fakeResponses) returned() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.outputs, "\n")
}

// The real Codex adapter, with a fake model behind it, works a task on the CueFlow host: it can use
// CueFlow's tools, and CueFlow refuses it the shell and file edits. By default Codex would let a model
// approve those without asking CueFlow. Needs codex-acp on PATH (npm install -g the spec in pins.txt)
// and no account; CUEFLOW_TEST_CODEX=1 makes its absence a failure, as in CI.
func TestCodexAsksCueFlow(t *testing.T) {
	if _, err := exec.LookPath("codex-acp"); err != nil {
		if os.Getenv("CUEFLOW_TEST_CODEX") != "" {
			t.Fatal(err)
		}
		t.Skip("codex-acp not found")
	}
	ran := filepath.Join(t.TempDir(), "ran")
	const done = "Finished by the fake model."
	for _, c := range []struct {
		name    string
		step    codexStep
		refused string // the start of CueFlow's note; "" = the step is allowed and the task completes
	}{
		{"cueflow tool", codexStep{"add_comment", map[string]any{"content": "Hello from Codex."}}, ""},
		{"shell outside the sandbox", codexStep{"exec_command", map[string]any{"cmd": "echo SHELL-RAN > '" + ran + "'",
			"sandbox_permissions": "require_escalated", "justification": "May I?"}}, `Refused "echo SHELL-RAN`},
		{"file edit", codexStep{"exec_command", map[string]any{
			"cmd": "apply_patch <<'EOF'\n*** Begin Patch\n*** Add File: new.txt\n+hello\n*** End Patch\nEOF"}}, `Refused "Edit files"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			model := &fakeResponses{steps: []codexStep{c.step, {"complete_task", map[string]any{"summary": done}}}}
			modelSrv := httptest.NewServer(model)
			defer modelSrv.Close()
			home := t.TempDir()
			config := fmt.Sprintf("model = %q\nmodel_provider = \"fake\"\n[model_providers.fake]\nname = \"Fake\"\nbase_url = %q\nwire_api = \"responses\"\nrequest_max_retries = 0\nstream_max_retries = 0\n",
				fakeCodexModel, modelSrv.URL+"/v1")
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}

			e := setup(t)
			e.crew.MCPBaseURL = e.api.URL
			var rt store.Connector
			if code := e.do("POST", "/connectors", map[string]any{"name": "Codex", "type": "acp_agent", "config": map[string]any{
				"preset": "codex", "env": map[string]any{"CODEX_HOME": home}, "timeout_minutes": 1}}, &rt); code != 201 {
				t.Fatalf("create runtime connector: %d", code)
			}
			var agent store.Agent
			if code := e.do("POST", "/agents", map[string]any{"name": "Codex", "slug": "codex", "runtime_connector_id": rt.ID}, &agent); code != 201 {
				t.Fatalf("create agent: %d", code)
			}
			var task store.Task
			e.do("POST", "/tasks", map[string]any{"title": "Try it", "assignee_agent_id": agent.ID}, &task)
			e.crew.RunPending(context.Background(), 1)

			got, _ := e.store.GetTask(context.Background(), task.ID)
			var msgs []store.TaskMessage
			e.do("GET", "/tasks/"+task.ID.String()+"/messages", nil, &msgs)
			var thread strings.Builder
			for _, m := range msgs {
				fmt.Fprintf(&thread, "%s: %s\n", m.Kind, m.Content)
			}
			if c.refused == "" {
				if got.Status != store.TaskReview || got.Result != done || !strings.Contains(thread.String(), "Hello from Codex.") {
					t.Fatalf("task: %s %q\n%s\nreturned to the model: %s", got.Status, got.Result, thread.String(), model.returned())
				}
				return
			}
			if !strings.Contains(thread.String(), c.refused) {
				t.Errorf("CueFlow was not asked: no %q in the thread\n%s\nreturned to the model: %s", c.refused, thread.String(), model.returned())
			}
			if got.Status == store.TaskReview {
				t.Errorf("a refused task must not look finished: %q", got.Result)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("the shell command ran")
			}
		})
	}
}
