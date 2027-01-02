package openai

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/j75689/cueflow/internal/llm"
)

// responsesTurn is the output items of one Responses API answer (reasoning, message, function_call),
// kept as the ProviderState of the assistant turn and sent back unchanged on the next call. Nothing
// is stored at the provider (store: false), so the encrypted reasoning travels with the run.
type responsesTurn []json.RawMessage

// responses makes one call through the Responses API (/responses).
func (c *Client) responses(ctx context.Context, req llm.Request) (*llm.Response, error) {
	input := make([]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		switch {
		case m.Role == llm.RoleAssistant:
			if prev, ok := m.ProviderState.(responsesTurn); ok {
				for _, item := range prev {
					input = append(input, item)
				}
				continue
			}
			if m.Content != "" {
				input = append(input, map[string]any{"type": "message", "role": "assistant", "content": m.Content})
			}
			for _, tc := range m.ToolCalls {
				input = append(input, map[string]any{"type": "function_call", "call_id": tc.ID, "name": tc.Name, "arguments": string(tc.Arguments)})
			}
		case m.Role == llm.RoleTool:
			input = append(input, map[string]any{"type": "function_call_output", "call_id": m.ToolCallID, "output": m.Content})
		default:
			input = append(input, map[string]any{"type": "message", "role": string(m.Role), "content": m.Content})
		}
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = c.maxTokens
	}
	body := map[string]any{"model": c.model, "input": input, "store": false, "max_output_tokens": maxTokens}
	if req.System != "" {
		body["instructions"] = req.System
	}
	if c.temperature != "" {
		var t float64
		if _, err := fmt.Sscan(c.temperature, &t); err == nil {
			body["temperature"] = t
		}
	}
	// Never dropped to retry a refusal, as on Chat Completions.
	if effort := cmp.Or(req.Effort, c.effort); effort != "" {
		body["reasoning"] = map[string]any{"effort": effort}
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			// Not strict: the API would otherwise make every schema strict, which MCP tool schemas
			// usually aren't written for.
			tools = append(tools, map[string]any{"type": "function", "name": t.Name, "description": t.Description,
				"parameters": t.Schema, "strict": false})
		}
		body["tools"] = tools
	}
	callCtx, cancel := context.WithTimeout(ctx, llm.CallTimeout)
	defer cancel()
	var hresp *http.Response
	for {
		delete(body, "stream")
		if !c.noStream.Load() {
			body["stream"] = true
		}
		delete(body, "include")
		if !c.noInclude.Load() {
			body["include"] = []string{"reasoning.encrypted_content"}
		}
		var err error
		if hresp, err = c.post(callCtx, c.endpoint("/responses"), body); err != nil {
			return nil, err
		}
		if hresp.StatusCode != http.StatusOK {
			data, _ := io.ReadAll(io.LimitReader(hresp.Body, 1<<20))
			hresp.Body.Close()
			if hresp.StatusCode == http.StatusBadRequest && body["include"] != nil && refusesInclude(data) {
				c.noInclude.Store(true)
				continue
			}
			if hresp.StatusCode == http.StatusBadRequest && body["stream"] != nil && c.dropStreaming(body, data) {
				continue
			}
			return nil, httpError(hresp.StatusCode, data)
		}
		break
	}
	defer hresp.Body.Close()
	var raw []byte
	var err error
	if strings.HasPrefix(hresp.Header.Get("Content-Type"), "text/event-stream") {
		raw, err = readResponsesStream(hresp.Body)
	} else {
		raw, err = io.ReadAll(io.LimitReader(hresp.Body, 16<<20))
	}
	if err != nil {
		return nil, err
	}
	return parseResponse(raw)
}

// refusesInclude reports whether a 400 refuses the request for encrypted reasoning, as OpenAI does for
// models that don't reason ("Encrypted content is not supported with this model."). Sending the call
// again without it loses nothing: models that do reason return it unasked when nothing is stored. A 400
// about the encrypted content of an earlier turn is not one, as it would fail the same way again.
func refusesInclude(refusal []byte) bool {
	var out struct {
		Error struct {
			Param string `json:"param"`
		} `json:"error"`
	}
	_ = json.Unmarshal(refusal, &out)
	r := strings.ToLower(string(refusal))
	return strings.HasPrefix(out.Error.Param, "include") || strings.Contains(r, "encrypted content is not supported") ||
		strings.Contains(r, "reasoning.encrypted_content")
}

// readResponsesStream returns the response object of a Responses API stream, from its terminal event
// (response.completed, or response.incomplete when the answer was cut short). The deltas before it
// repeat what that object holds, so they are skipped. A failed response or an error event is an
// error; only its error part is quoted, never the output.
func readResponsesStream(body io.Reader) ([]byte, error) {
	r := &io.LimitedReader{R: body, N: maxStream + 1}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxStream)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		var ev struct {
			Type     string          `json:"type"`
			Response json.RawMessage `json:"response"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			if r.N <= 0 { // the cap cut this event short
				break
			}
			return nil, fmt.Errorf("llm: decode stream: %w", err)
		}
		switch ev.Type {
		case "response.completed", "response.incomplete":
			return ev.Response, nil
		case "response.failed":
			var failed struct {
				Error json.RawMessage `json:"error"`
			}
			_ = json.Unmarshal(ev.Response, &failed)
			return nil, responseError(string(failed.Error))
		case "error":
			return nil, responseError(data)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("llm: read stream: %w", err)
	}
	if r.N <= 0 {
		return nil, fmt.Errorf("llm: the answer stream is over %d MB", maxStream>>20)
	}
	return nil, fmt.Errorf("llm: the answer stream ended before the response was complete")
}

func responseError(msg string) error {
	if llm.IsOverflowText(msg) {
		return fmt.Errorf("llm: %w: %.400s", llm.ErrContextOverflow, msg)
	}
	return fmt.Errorf("llm: response failed: %.400s", msg)
}

// parseResponse turns a Responses API response object into the assistant turn.
func parseResponse(raw []byte) (*llm.Response, error) {
	var out struct {
		Status            string            `json:"status"`
		Output            []json.RawMessage `json:"output"`
		Error             json.RawMessage   `json:"error"`
		IncompleteDetails struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Usage struct {
			InputTokens        int64 `json:"input_tokens"`
			OutputTokens       int64 `json:"output_tokens"`
			InputTokensDetails struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("llm: decode: %w", err)
	}
	if out.Status == "failed" {
		return nil, responseError(string(out.Error))
	}
	if len(out.Output) == 0 && out.Status != "incomplete" {
		return nil, fmt.Errorf("llm: empty response")
	}
	msg := llm.Message{Role: llm.RoleAssistant, ProviderState: responsesTurn(out.Output)}
	var text strings.Builder
	refused := false
	for _, item := range out.Output {
		var it struct {
			Type      string `json:"type"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Content   []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
		}
		if err := json.Unmarshal(item, &it); err != nil {
			return nil, fmt.Errorf("llm: decode: %w", err)
		}
		switch it.Type {
		case "message":
			for _, part := range it.Content {
				switch part.Type {
				case "output_text":
					text.WriteString(part.Text)
				case "refusal":
					text.WriteString(part.Refusal)
					refused = true
				}
			}
		case "function_call":
			args := json.RawMessage(it.Arguments)
			if !json.Valid(args) {
				args = json.RawMessage(`{}`)
			}
			msg.ToolCalls = append(msg.ToolCalls, llm.ToolCall{ID: it.CallID, Name: it.Name, Arguments: args})
		}
	}
	msg.Content = text.String()
	stop := "end"
	switch {
	case len(msg.ToolCalls) > 0:
		stop = "tool_use"
	case refused:
		stop = "refusal"
	case out.Status == "incomplete" && out.IncompleteDetails.Reason == "max_output_tokens":
		stop = "max_tokens"
	case out.Status == "incomplete" && out.IncompleteDetails.Reason == "content_filter":
		stop = "refusal"
	}
	return &llm.Response{Message: msg, StopReason: stop,
		Usage: llm.Usage{InputTokens: out.Usage.InputTokens, OutputTokens: out.Usage.OutputTokens,
			CacheReadTokens: out.Usage.InputTokensDetails.CachedTokens}}, nil
}
