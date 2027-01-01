package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/j75689/cueflow/internal/connector"
	"github.com/j75689/cueflow/internal/llm"
)

// Connectors that stay on Chat Completions send exactly the bytes they sent before the Responses API
// was added: the URL and body of a request with every part (system, tool call, tool result, tools,
// effort, temperature) are compared whole.
func TestChatRequestsUnchanged(t *testing.T) {
	fakeADC(t, "service_account")
	const rest = `"messages":[{"role":"system","content":"sys"},{"role":"user","content":"hi"},` +
		`{"role":"assistant","content":null,"tool_calls":[{"id":"c0","type":"function","function":{"name":"read_file","arguments":"{\"name\":\"a.md\"}"}}]},` +
		`{"role":"tool","content":"text","tool_call_id":"c0"}],"model":"google/m","reasoning_effort":"high","stream":true,"stream_options":{"include_usage":true},` +
		`"temperature":0.5,"tools":[{"function":{"description":"Read a file","name":"read_file","parameters":{"properties":{"name":{"type":"string"}},"type":"object"}},"type":"function"}]}`
	for _, c := range []struct {
		name, typ string
		cfg       connector.Config
		url, body string
	}{
		{"deepseek", "openai", connector.Config{"provider": "deepseek"}, "/v1/chat/completions", `{"max_tokens":700,` + rest},
		{"ollama", "openai", connector.Config{"provider": "ollama"}, "/v1/chat/completions", `{"max_tokens":700,` + rest},
		{"vllm", "openai", connector.Config{"provider": "vllm"}, "/v1/chat/completions", `{"max_tokens":700,` + rest},
		{"localai", "openai", connector.Config{"provider": "localai"}, "/v1/chat/completions", `{"max_tokens":700,` + rest},
		{"openai_compatible", "openai", connector.Config{"provider": "openai_compatible"}, "/v1/chat/completions", `{"max_tokens":700,` + rest},
		{"openrouter", "openai", connector.Config{"provider": "openrouter"}, "/v1/chat/completions", `{"max_tokens":700,` + rest},
		{"azure legacy", "openai", connector.Config{"provider": "azure", "api_key": "k", "api_version": "2024-10-21"},
			"/v1/deployments/google%2Fm/chat/completions?api-version=2024-10-21", `{"max_completion_tokens":700,` + rest},
		// OpenAI and Azure's v1 endpoint when the connector asks for Chat Completions.
		{"openai chat", "openai", connector.Config{"provider": "openai", "api": "chat"}, "/v1/chat/completions", `{"max_tokens":700,` + rest},
		{"azure v1 chat", "openai", connector.Config{"provider": "azure", "api_key": "k", "api": "chat"}, "/v1/chat/completions", `{"max_completion_tokens":700,` + rest},
		{"gemini_vertex", "gemini_vertex", connector.Config{"project_id": "p"}, "/v1/chat/completions", `{"max_tokens":700,` + rest},
	} {
		t.Run(c.name, func(t *testing.T) {
			var url, body string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				url, body = r.URL.RequestURI(), string(raw)
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`))
			}))
			defer srv.Close()
			cfg := connector.Config{"base_url": srv.URL + "/v1", "model": "google/m", "temperature": "0.5", "effort": "low"}
			for k, v := range c.cfg {
				cfg[k] = v
			}
			inst, err := connector.Build(c.typ, cfg, connector.Env{})
			if err != nil {
				t.Fatal(err)
			}
			_, err = inst.(connector.LLM).Chat(context.Background(), llm.Request{
				System: "sys",
				Messages: []llm.Message{
					{Role: llm.RoleUser, Content: "hi"},
					{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "c0", Name: "read_file", Arguments: json.RawMessage(`{"name":"a.md"}`)}}},
					{Role: llm.RoleTool, ToolCallID: "c0", Content: "text"},
				},
				Tools: []llm.Tool{{Name: "read_file", Description: "Read a file", Schema: map[string]any{
					"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}}}},
				MaxTokens: 700,
				Effort:    "high",
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(url, c.url) {
				t.Errorf("url %s, want ...%s", url, c.url)
			}
			if body != c.body {
				t.Errorf("body:\n%s\nwant:\n%s", body, c.body)
			}
		})
	}
}
