package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/j75689/cueflow/internal/connector"
	"github.com/j75689/cueflow/internal/llm"
)

// responsesSSE writes a response object as a Responses API stream: the events before it (a delta the
// connector skips), then the terminal event of the given type.
func responsesSSE(w http.ResponseWriter, terminal, response string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"status\":\"in_progress\",\"output\":[]}}\n\n")
	fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"ignored\"}\n\n")
	fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q,\"response\":%s}\n\n", terminal, terminal, response)
}

func buildResponses(t *testing.T, cfg connector.Config) connector.LLM {
	t.Helper()
	inst, err := connector.Build("openai", cfg, connector.Env{})
	if err != nil {
		t.Fatal(err)
	}
	return inst.(connector.LLM)
}

// A run with tools over three turns on the Responses API: each turn's output items (the encrypted
// reasoning included) go back byte for byte on the next call, each function_call is answered by a
// function_call_output with its call_id, and nothing relies on the provider keeping the conversation.
func TestResponsesToolLoop(t *testing.T) {
	const (
		rs1 = `{"id":"rs_1","type":"reasoning","summary":[],"encrypted_content":"gAAAA-enc-one"}`
		fc1 = `{"id":"fc_1","type":"function_call","status":"completed","call_id":"call_1","name":"read_file","arguments":"{\"name\":\"a.md\"}"}`
		rs2 = `{"id":"rs_2","type":"reasoning","summary":[],"encrypted_content":"gAAAA-enc-two"}`
		fc2 = `{"id":"fc_2","type":"function_call","status":"completed","call_id":"call_2","name":"list_files","arguments":"{}"}`
		msg = `{"id":"msg_3","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"done","annotations":[]}]}`
	)
	answers := []string{
		`{"status":"completed","output":[` + rs1 + `,` + fc1 + `],"usage":{"input_tokens":100,"output_tokens":20,"input_tokens_details":{"cached_tokens":0}}}`,
		`{"status":"completed","output":[` + rs2 + `,` + fc2 + `],"usage":{"input_tokens":150,"output_tokens":20,"input_tokens_details":{"cached_tokens":100}}}`,
		`{"status":"completed","output":[` + msg + `],"usage":{"input_tokens":200,"output_tokens":5,"input_tokens_details":{"cached_tokens":150}}}`,
	}
	var raws []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("request: %s %v", r.URL.Path, r.Header)
		}
		raw, _ := io.ReadAll(r.Body)
		raws = append(raws, string(raw))
		responsesSSE(w, "response.completed", answers[len(raws)-1])
	}))
	defer srv.Close()
	model := buildResponses(t, connector.Config{"provider": "openai", "api": "responses", "base_url": srv.URL + "/v1", "api_key": "sk-test", "model": "gpt-5.6-sol", "effort": "high"})

	msgs := []llm.Message{{Role: llm.RoleUser, Content: "summarize a.md"}}
	tools := []llm.Tool{
		{Name: "read_file", Description: "Read a file", Schema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}}},
		{Name: "list_files", Description: "List files", Schema: map[string]any{"type": "object", "properties": map[string]any{}}},
	}
	var resp *llm.Response
	for turn := range 3 {
		var err error
		resp, err = model.Chat(context.Background(), llm.Request{System: "sys", Messages: msgs, Tools: tools})
		if err != nil {
			t.Fatalf("turn %d: %v", turn+1, err)
		}
		msgs = append(msgs, resp.Message)
		for _, tc := range resp.Message.ToolCalls {
			msgs = append(msgs, llm.Message{Role: llm.RoleTool, ToolCallID: tc.ID, Content: "result of " + tc.Name})
		}
		if turn < 2 && (resp.StopReason != "tool_use" || len(resp.Message.ToolCalls) != 1) {
			t.Fatalf("turn %d: %+v", turn+1, resp)
		}
	}
	if resp.StopReason != "end" || resp.Message.Content != "done" || len(raws) != 3 {
		t.Fatalf("last turn: %+v after %d calls", resp, len(raws))
	}
	if resp.Usage.InputTokens != 200 || resp.Usage.OutputTokens != 5 || resp.Usage.CacheReadTokens != 150 {
		t.Errorf("usage: %+v", resp.Usage)
	}

	for i, raw := range raws {
		var b map[string]any
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			t.Fatal(err)
		}
		if b["store"] != false || fmt.Sprint(b["include"]) != "[reasoning.encrypted_content]" || b["instructions"] != "sys" ||
			b["model"] != "gpt-5.6-sol" || b["stream"] != true || b["max_output_tokens"] != float64(8000) {
			t.Errorf("call %d: %v", i+1, b)
		}
		if _, ok := b["previous_response_id"]; ok {
			t.Errorf("call %d sent previous_response_id", i+1)
		}
		if r, _ := b["reasoning"].(map[string]any); r["effort"] != "high" {
			t.Errorf("call %d reasoning: %v", i+1, b["reasoning"])
		}
		for _, tool := range b["tools"].([]any) {
			if tl := tool.(map[string]any); tl["type"] != "function" || tl["strict"] != false || tl["parameters"] == nil {
				t.Errorf("call %d tool: %v", i+1, tl)
			}
		}
	}
	// The third call carries the whole run, in order, with the earlier output items unchanged.
	wantInput := `"input":[{"content":"summarize a.md","role":"user","type":"message"},` + rs1 + `,` + fc1 + `,` +
		`{"call_id":"call_1","output":"result of read_file","type":"function_call_output"},` + rs2 + `,` + fc2 + `,` +
		`{"call_id":"call_2","output":"result of list_files","type":"function_call_output"}]`
	if !strings.Contains(raws[2], wantInput) {
		t.Errorf("third call:\n%s\nwant it to contain:\n%s", raws[2], wantInput)
	}
	if !strings.Contains(raws[1], rs1) {
		t.Errorf("second call lost the reasoning item: %s", raws[1])
	}
}

// Turns this connector didn't answer on the Responses API (e.g. from Chat Completions before the
// connector was switched) are rebuilt from their text and tool calls.
func TestResponsesInputFromPlainHistory(t *testing.T) {
	var raw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		raw = string(b)
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`))
	}))
	defer srv.Close()
	model := buildResponses(t, connector.Config{"provider": "openai", "api": "responses", "base_url": srv.URL, "model": "m"})
	_, err := model.Chat(context.Background(), llm.Request{Messages: []llm.Message{
		{Role: llm.RoleUser, Content: "hi"},
		{Role: llm.RoleAssistant, Content: "Reading.", ToolCalls: []llm.ToolCall{{ID: "c0", Name: "read_file", Arguments: json.RawMessage(`{"name":"a.md"}`)}}},
		{Role: llm.RoleTool, ToolCallID: "c0", Content: "text"},
	}, MaxTokens: 300})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"include":["reasoning.encrypted_content"],"input":[{"content":"hi","role":"user","type":"message"},` +
		`{"content":"Reading.","role":"assistant","type":"message"},` +
		`{"arguments":"{\"name\":\"a.md\"}","call_id":"c0","name":"read_file","type":"function_call"},` +
		`{"call_id":"c0","output":"text","type":"function_call_output"}],"max_output_tokens":300,"model":"m","store":false,"stream":true}`
	if raw != want {
		t.Errorf("body:\n%s\nwant:\n%s", raw, want)
	}
}

// The answer comes from the stream's terminal event, or from a plain body when the server doesn't
// stream; a server that refuses streaming gets plain requests from then on.
func TestResponsesStreamAndBody(t *testing.T) {
	const answer = `{"status":"completed","output":[` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Reading "},{"type":"output_text","text":"the file."}]},` +
		`{"type":"function_call","call_id":"c1","name":"read_file","arguments":"{\"name\":\"a.md\"}"},` +
		`{"type":"function_call","call_id":"c2","name":"list_files","arguments":"not json"}],` +
		`"usage":{"input_tokens":120,"output_tokens":30,"input_tokens_details":{"cached_tokens":100}}}`
	for _, mode := range []string{"stream", "body", "refuses stream"} {
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			bodies = append(bodies, b)
			switch {
			case mode == "refuses stream" && b["stream"] != nil:
				http.Error(w, `{"error":{"message":"Unsupported parameter: stream"}}`, http.StatusBadRequest)
			case mode == "stream":
				responsesSSE(w, "response.completed", answer)
			default:
				_, _ = w.Write([]byte(answer))
			}
		}))
		model := buildResponses(t, connector.Config{"provider": "openai", "api": "responses", "base_url": srv.URL, "model": "m"})
		for range 2 {
			resp, err := model.Chat(context.Background(), llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Content: "go"}}})
			if err != nil {
				t.Fatalf("%s: %v", mode, err)
			}
			if resp.Message.Content != "Reading the file." || resp.StopReason != "tool_use" || len(resp.Message.ToolCalls) != 2 ||
				resp.Message.ToolCalls[0].ID != "c1" || string(resp.Message.ToolCalls[0].Arguments) != `{"name":"a.md"}` ||
				string(resp.Message.ToolCalls[1].Arguments) != `{}` {
				t.Fatalf("%s: %+v", mode, resp.Message)
			}
			if resp.Usage.InputTokens != 120 || resp.Usage.OutputTokens != 30 || resp.Usage.CacheReadTokens != 100 {
				t.Fatalf("%s usage: %+v", mode, resp.Usage)
			}
		}
		srv.Close()
		// Refused once, then plain; the second call is plain at once.
		if mode == "refuses stream" && (len(bodies) != 3 || bodies[1]["stream"] != nil || bodies[2]["stream"] != nil) {
			t.Fatalf("refuses stream: %d requests: %v", len(bodies), bodies)
		}
	}
}

// A model that refuses the request for encrypted reasoning (OpenAI's that don't reason do) is asked again
// without it, still streaming, and not asked for it again. Any other 400, one about an earlier turn's
// encrypted content included, fails after one request.
func TestResponsesIncludeRefused(t *testing.T) {
	for _, c := range []struct {
		name, refusal string
		retried       bool
	}{
		{"OpenAI", `{"error":{"message":"Encrypted content is not supported with this model.","type":"invalid_request_error","param":"include","code":null}}`, true},
		{"gateway text", "include is not supported (reasoning.encrypted_content)", true},
		{"another param", `{"error":{"message":"Unsupported parameter: 'temperature' is not supported with this model.","param":"temperature"}}`, false},
		{"unreadable content", `{"error":{"message":"The encrypted content gAAA could not be verified.","param":null,"code":"invalid_encrypted_content"}}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var bodies []map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var b map[string]any
				_ = json.NewDecoder(r.Body).Decode(&b)
				bodies = append(bodies, b)
				if b["include"] != nil {
					http.Error(w, c.refusal, http.StatusBadRequest)
					return
				}
				responsesSSE(w, "response.completed", `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
			}))
			defer srv.Close()
			model := buildResponses(t, connector.Config{"provider": "openai", "api": "responses", "base_url": srv.URL, "model": "gpt-4.1"})
			chat := func() error {
				_, err := model.Chat(context.Background(), llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}})
				return err
			}
			err := chat()
			if !c.retried {
				if err == nil || len(bodies) != 1 {
					t.Fatalf("%v after %d requests, want the error after 1", err, len(bodies))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := chat(); err != nil || len(bodies) != 3 {
				t.Fatalf("second call: %v, %d requests in all, want 3", err, len(bodies))
			}
			for _, b := range bodies[1:] {
				if b["include"] != nil || b["stream"] != true || b["store"] != false {
					t.Errorf("sent after the refusal: %v", b)
				}
			}
		})
	}
}

// A prompt longer than the window is llm.ErrContextOverflow whether it's refused with a 400 or fails
// inside a 200 stream; other failures keep their own text, and a stream cut before its terminal
// event is an error, not an empty answer.
func TestResponsesErrors(t *testing.T) {
	for _, c := range []struct {
		name     string
		write    func(w http.ResponseWriter)
		overflow bool
		text     string
	}{
		{"400 overflow", func(w http.ResponseWriter) {
			http.Error(w, `{"error":{"code":"context_length_exceeded","message":"Your input exceeds the context window of this model."}}`, http.StatusBadRequest)
		}, true, ""},
		{"failed in stream", func(w http.ResponseWriter) {
			responsesSSE(w, "response.failed", `{"status":"failed","output":[],"error":{"code":"context_length_exceeded","message":"Your input exceeds the context window of this model."}}`)
		}, true, ""},
		{"error event", func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: error\ndata: {\"type\":\"error\",\"code\":\"server_error\",\"message\":\"The server had an error\"}\n\n")
		}, false, "The server had an error"},
		{"failed body", func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"status":"failed","output":[],"error":{"code":"server_error","message":"boom"}}`))
		}, false, "boom"},
		{"cut stream", func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{}}\n\n")
		}, false, "ended before the response was complete"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { c.write(w) }))
		_, err := buildResponses(t, connector.Config{"provider": "openai", "api": "responses", "base_url": srv.URL, "model": "m"}).
			Chat(context.Background(), llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}})
		srv.Close()
		if err == nil || errors.Is(err, llm.ErrContextOverflow) != c.overflow || !strings.Contains(err.Error(), c.text) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// reasoning.effort is the agent's effort, else the connector's, else not sent. A refusal fails the
// call after one request: it isn't retried without the effort.
func TestResponsesEffort(t *testing.T) {
	var bodies []map[string]any
	refuse := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		if refuse {
			http.Error(w, `{"error":{"message":"Unsupported value: 'reasoning.effort' does not support 'xhigh' with this model.","param":"reasoning.effort","code":"unsupported_value"}}`, http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`))
	}))
	defer srv.Close()
	sent := func(cfgEffort, reqEffort string) (any, error) {
		t.Helper()
		bodies = nil
		_, err := buildResponses(t, connector.Config{"provider": "openai", "api": "responses", "base_url": srv.URL, "model": "m", "effort": cfgEffort}).
			Chat(context.Background(), llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}, Effort: reqEffort})
		return bodies[len(bodies)-1]["reasoning"], err
	}
	if v, err := sent("", ""); v != nil || err != nil {
		t.Fatalf("blank: reasoning %v sent (%v)", v, err)
	}
	if v, err := sent("medium", ""); fmt.Sprint(v) != "map[effort:medium]" || err != nil {
		t.Fatalf("connector only: %v %v", v, err)
	}
	if v, err := sent("medium", "high"); fmt.Sprint(v) != "map[effort:high]" || err != nil {
		t.Fatalf("agent over connector: %v %v", v, err)
	}
	refuse = true
	if v, err := sent("", "xhigh"); err == nil || !strings.Contains(err.Error(), "reasoning.effort") || len(bodies) != 1 || fmt.Sprint(v) != "map[effort:xhigh]" {
		t.Fatalf("refused: %v after %d requests, want the error after 1", err, len(bodies))
	}
}

// A refusal part is a refusal; an answer cut short by max_output_tokens or a content filter says so.
func TestResponsesStopReasons(t *testing.T) {
	for answer, want := range map[string]string{
		`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"I can't help with that."}]}]}`:       "refusal",
		`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"reasoning","summary":[],"encrypted_content":"x"}]}`: "max_tokens",
		`{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}`:                                                             "refusal",
		`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]}]}`:                           "end",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			responsesSSE(w, map[bool]string{true: "response.incomplete", false: "response.completed"}[strings.Contains(answer, "incomplete")], answer)
		}))
		resp, err := buildResponses(t, connector.Config{"provider": "openai", "api": "responses", "base_url": srv.URL, "model": "m"}).
			Chat(context.Background(), llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}})
		srv.Close()
		if err != nil || resp.StopReason != want {
			t.Errorf("%s: %v %+v, want %s", answer, err, resp, want)
		}
		if want == "refusal" && strings.Contains(answer, `"refusal":`) && resp.Message.Content != "I can't help with that." {
			t.Errorf("refusal text: %q", resp.Message.Content)
		}
	}
}

// auto picks Responses for OpenAI's own address and Azure's v1 endpoint and Chat Completions for the rest,
// a server saved under provider openai with its own base URL included; an
// explicit choice wins; an unknown one, or Responses on Azure's legacy endpoint, is refused.
func TestAPIResolution(t *testing.T) {
	srv, got := recorder(t)
	for _, c := range []struct {
		cfg  connector.Config
		path string
	}{
		{connector.Config{}, "/v1/chat/completions"},
		{connector.Config{"provider": "openai"}, "/v1/chat/completions"},
		{connector.Config{"provider": "openai", "api": "auto"}, "/v1/chat/completions"},
		{connector.Config{"provider": "openai", "api": "responses"}, "/v1/responses"},
		{connector.Config{"provider": "openai", "api": "chat"}, "/v1/chat/completions"},
		{connector.Config{"provider": "azure", "api_key": "k"}, "/v1/responses"},
		{connector.Config{"provider": "azure", "api_key": "k", "api_version": "2024-10-21"}, "/v1/deployments/m/chat/completions"},
		{connector.Config{"provider": "openrouter"}, "/v1/chat/completions"},
		{connector.Config{"provider": "openrouter", "api": "responses"}, "/v1/responses"},
		{connector.Config{"provider": "deepseek"}, "/v1/chat/completions"},
		{connector.Config{"provider": "ollama"}, "/v1/chat/completions"},
		{connector.Config{"provider": "ollama", "api": "responses"}, "/v1/responses"},
		{connector.Config{"provider": "vllm"}, "/v1/chat/completions"},
		{connector.Config{"provider": "localai"}, "/v1/chat/completions"},
		{connector.Config{"provider": "openai_compatible"}, "/v1/chat/completions"},
	} {
		c.cfg["base_url"], c.cfg["model"] = srv.URL+"/v1", "m"
		ping(t, c.cfg)
		if got.path != c.path {
			t.Errorf("%v: %s, want %s", c.cfg, got.path, c.path)
		}
	}
	for cfg, want := range map[string]connector.Config{
		`"API" must be one of`:      {"provider": "openai", "model": "m", "api": "assistants"},
		"needs Azure's v1 endpoint": {"provider": "azure", "base_url": "https://x/openai", "api_key": "k", "model": "m", "api_version": "2024-10-21", "api": "responses"},
	} {
		if _, err := connector.Build("openai", want, connector.Env{}); err == nil || !strings.Contains(err.Error(), cfg) {
			t.Errorf("%v: %v, want an error saying %q", want, err, cfg)
		}
	}
}

// redirect sends every request to the test server at to, keeping the URL it was meant for.
type redirect struct {
	to   string
	sent string
}

func (r *redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	r.sent = req.URL.String()
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = "http", r.to
	return http.DefaultTransport.RoundTrip(req)
}

// For provider openai, auto goes by the base URL's host: blank, api.openai.com or a regional host is
// OpenAI; a name that only looks like it is not.
func TestAPIResolutionByHost(t *testing.T) {
	srv, _ := recorder(t)
	for _, c := range []struct{ base, api, want string }{
		{"", "", "https://api.openai.com/v1/responses"},
		{"", "auto", "https://api.openai.com/v1/responses"},
		{"", "chat", "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/v1/", "", "https://api.openai.com/v1/responses"},
		{"https://API.OpenAI.com:443/v1", "", "https://API.OpenAI.com:443/v1/responses"},
		{"https://eu.api.openai.com/v1", "", "https://eu.api.openai.com/v1/responses"},
		{"https://api.openai.com.example.com/v1", "", "https://api.openai.com.example.com/v1/chat/completions"},
		{"https://myapi.openai.com/v1", "", "https://myapi.openai.com/v1/chat/completions"},
		{"https://gateway.example.com/api.openai.com/v1", "", "https://gateway.example.com/api.openai.com/v1/chat/completions"},
	} {
		rt := &redirect{to: strings.TrimPrefix(srv.URL, "http://")}
		inst, err := connector.Build("openai", connector.Config{"provider": "openai", "base_url": c.base, "api": c.api, "model": "m"},
			connector.Env{HTTPClient: &http.Client{Transport: rt}})
		if err != nil {
			t.Fatal(err)
		}
		if res, err := inst.Test(context.Background()); err != nil || !res.OK || rt.sent != c.want {
			t.Errorf("base %q, api %q: sent to %s, want %s (%+v %v)", c.base, c.api, rt.sent, c.want, res, err)
		}
	}
}

// The connection test sends a tool and the connector's effort, as a run does, on both APIs, and
// passes whether the model answers in text or calls the tool.
func TestConnectionTestSendsTool(t *testing.T) {
	for _, api := range []string{"chat", "responses"} {
		var b map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&b)
			if api == "responses" {
				_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"function_call","call_id":"c1","name":"pong","arguments":"{}"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,
				"tool_calls":[{"id":"c1","type":"function","function":{"name":"pong","arguments":"{}"}}]}}]}`))
		}))
		inst, err := connector.Build("openai", connector.Config{"provider": "openai", "api": api, "base_url": srv.URL, "model": "gpt-6-sol", "effort": "high"}, connector.Env{})
		if err != nil {
			t.Fatal(err)
		}
		res, err := inst.Test(context.Background())
		srv.Close()
		if err != nil || !res.OK || res.Message != "gpt-6-sol called the test tool" {
			t.Fatalf("%s: %+v %v", api, res, err)
		}
		tools, _ := b["tools"].([]any)
		if len(tools) != 1 || !strings.Contains(fmt.Sprint(tools[0]), "pong") {
			t.Errorf("%s: tools sent: %v", api, b["tools"])
		}
		effort := b["reasoning_effort"]
		if api == "responses" {
			effort = b["reasoning"].(map[string]any)["effort"]
		}
		if effort != "high" {
			t.Errorf("%s: effort sent: %v", api, effort)
		}
	}
}
