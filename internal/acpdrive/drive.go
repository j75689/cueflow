// Package acpdrive runs one prompt through an external ACP agent (Claude Code, Codex, ...) with
// CueFlow's sandbox policy: only CueFlow's MCP tools, web fetch/search (when allowed) and thinking
// are permitted; shell, file reads/edits and everything else touching the host is refused.
// It is shared by the server (agents run on the CueFlow host) and by runners (agents run on a
// registered machine); each supplies a Sink that receives the agent's activity.
package acpdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/j75689/cueflow/internal/acpx"
	"github.com/j75689/cueflow/internal/connector"
)

// ServerName is how CueFlow's tool server appears to external agents (tools become
// mcp__cueflow__<tool> in Claude Code).
const ServerName = "cueflow"

// Sink receives what the agent does. Kinds: "message", "tool_call", "tool_result".
type Sink interface {
	Say(ctx context.Context, kind, content string, data any)
	// System records a note from CueFlow itself (e.g. a refused action).
	System(ctx context.Context, text string)
}

// ShellRule is the line of CueFlow's prompt that tells an external agent it has no shell. A runner
// whose owner allowed the shell swaps it for ShellRuleAllowed (see hostPrompt).
const ShellRule = `- Do all task work through the "cueflow" tools. Shell commands, file edits and local file access are
  not available and will be refused; do not try them.`

// ShellRuleAllowed replaces ShellRule on a runner that allows the shell.
const ShellRuleAllowed = `- Do the task's work on this machine: you may run shell commands, edit files and use git and gh in your
  working directory, with the credentials this machine gives you. Report through the "cueflow" tools:
  cueflow.add_comment for progress, and finish with cueflow.complete_task (or cueflow.ask_human). Never print tokens.`

// hostPrompt adapts the prompt to what the machine allows.
func hostPrompt(prompt string, allowHost bool) string {
	if !allowHost {
		return prompt
	}
	return strings.Replace(prompt, ShellRule, ShellRuleAllowed, 1)
}

type Params struct {
	Launch     connector.RuntimeLaunch
	AuthMethod string
	AllowWeb   bool
	// AllowHost lets the agent use its own tools on this machine: shell, file reads and edits. Only the
	// machine's owner decides this (the runner's allow_shell); it is never taken from the server.
	AllowHost bool
	// Dir is the agent's working directory. Empty means a fresh temporary one, removed afterwards.
	Dir string
	// MCPURL is CueFlow's per-run tool server.
	MCPURL string
	Prompt string
	// Ended is closed when a terminal CueFlow tool finished the task; the agent is then stopped.
	Ended <-chan struct{}
	Sink  Sink
	// CredentialHint is appended to authentication failures.
	CredentialHint string
	// Model, when set, is selected through the agent's "model" session option (by id or name,
	// case-insensitive). The run fails, listing what is available, if the agent offers no such model.
	Model string
	// Effort, when set, is selected through the agent's "thought_level" session option, after the
	// model (the levels depend on it), by value or name, case-insensitive. The run fails, listing the
	// levels, if the agent offers no such level or no such option.
	Effort string
}

// modelChoice is one selectable value of an agent's select option (model, effort).
type modelChoice struct{ value, name string }

// modelOption finds the agent's model selector in a new session: the select option of category
// "model" (or, failing that, one whose id is "model") and its values.
func modelOption(opts []acp.SessionConfigOption) (id string, choices []modelChoice, ok bool) {
	for _, o := range opts {
		s := o.Select
		if s == nil {
			continue
		}
		isModel := (s.Category != nil && *s.Category == acp.SessionConfigOptionCategoryModel) || string(s.Id) == "model"
		if !isModel {
			continue
		}
		return string(s.Id), selectChoices(s), true
	}
	return "", nil, false
}

// effortOption finds the agent's effort selector: the select option of category "thought_level" (by
// category only: the ids differ between agents), its values and its current value.
func effortOption(opts []acp.SessionConfigOption) (id string, choices []modelChoice, current string, ok bool) {
	for _, o := range opts {
		s := o.Select
		if s == nil || s.Category == nil || *s.Category != acp.SessionConfigOptionCategoryThoughtLevel {
			continue
		}
		return string(s.Id), selectChoices(s), string(s.CurrentValue), true
	}
	return "", nil, "", false
}

// selectChoices lists a select option's values, grouped or not.
func selectChoices(s *acp.SessionConfigOptionSelect) []modelChoice {
	var choices []modelChoice
	add := func(list []acp.SessionConfigSelectOption) {
		for _, c := range list {
			choices = append(choices, modelChoice{value: string(c.Value), name: c.Name})
		}
	}
	if s.Options.Ungrouped != nil {
		add(*s.Options.Ungrouped)
	}
	if s.Options.Grouped != nil {
		for _, g := range *s.Options.Grouped {
			add(g.Options)
		}
	}
	return choices
}

func choiceValues(choices []modelChoice) string {
	values := make([]string, 0, len(choices))
	for _, c := range choices {
		values = append(values, c.value)
	}
	return strings.Join(values, ", ")
}

// ErrNotOffered is behind a model or effort the agent doesn't offer (or confirms differently): the
// same agent fails it again on every run, so such a run is not retried. An error from the set request
// itself is not one, as it may pass.
var ErrNotOffered = errors.New("not offered by the agent")

// notOffered is an ErrNotOffered with its own text.
type notOffered struct{ msg string }

func (e notOffered) Error() string { return e.msg }
func (notOffered) Unwrap() error   { return ErrNotOffered }

func notOfferedf(format string, args ...any) error {
	return notOffered{fmt.Sprintf(format, args...)}
}

// pickModel resolves what the user typed to one of the agent's model values.
func pickModel(choices []modelChoice, want string) (string, bool) {
	for _, c := range choices {
		if strings.EqualFold(c.value, want) {
			return c.value, true
		}
	}
	for _, c := range choices {
		if strings.EqualFold(c.name, want) {
			return c.value, true
		}
	}
	return "", false
}

// selectModel sets the model and returns the session's options after it, which can differ by model.
func selectModel(ctx context.Context, conn *acp.ClientSideConnection, sess acp.NewSessionResponse, want string) ([]acp.SessionConfigOption, error) {
	id, choices, ok := modelOption(sess.ConfigOptions)
	if !ok {
		return nil, notOfferedf("this agent does not let clients choose a model; leave Model blank")
	}
	value, found := pickModel(choices, want)
	if !found {
		return nil, notOfferedf("model %q is not offered by this agent; available: %s", want, choiceValues(choices))
	}
	resp, err := conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
		ConfigId: acp.SessionConfigId(id), SessionId: sess.SessionId, Value: acp.SessionConfigValueId(value)}})
	return resp.ConfigOptions, err
}

// selectEffort sets the effort among the session's options opts and returns the level the agent
// confirmed (its current value after the set, else the value set). It never picks another level, and
// an agent that confirms another one fails the run.
func selectEffort(ctx context.Context, conn *acp.ClientSideConnection, session acp.SessionId, opts []acp.SessionConfigOption, want string) (string, error) {
	id, choices, _, ok := effortOption(opts)
	if !ok {
		return "", notOfferedf("this agent offers no effort setting for this model; leave Effort blank")
	}
	value, found := pickModel(choices, want)
	if !found {
		return "", notOfferedf("effort %q is not offered by this agent for this model; available: %s", want, choiceValues(choices))
	}
	resp, err := conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
		ConfigId: acp.SessionConfigId(id), SessionId: session, Value: acp.SessionConfigValueId(value)}})
	if err != nil {
		return "", err
	}
	if _, _, current, ok := effortOption(resp.ConfigOptions); ok && current != "" {
		if !strings.EqualFold(current, value) {
			return "", notOfferedf("effort %q was set but the agent confirmed %q", value, current)
		}
		return current, nil
	}
	return value, nil
}

// askModes are the session modes in which an agent asks its client before it acts, best first, for a
// machine that does or does not let the agent work on it. "default" is what Claude Code and Gemini CLI
// call it. Codex has "read-only": it asks before edits and before a command leaves its sandbox, where
// its own default ("agent") lets a reviewer model approve both. Where the shell is allowed, Codex keeps
// its mode, as it may do all that anyway.
func askModes(allowHost bool) []string {
	if allowHost {
		return []string{"default"}
	}
	return []string{"default", "read-only"}
}

// modeOption finds the agent's session mode selector among its config options, for an agent that
// lists its modes only there, and the modes it offers.
func modeOption(opts []acp.SessionConfigOption) (id string, modes []string) {
	for _, o := range opts {
		s := o.Select
		if s == nil || !(s.Category != nil && *s.Category == acp.SessionConfigOptionCategoryMode || string(s.Id) == "mode") {
			continue
		}
		var values []acp.SessionConfigSelectOption
		if s.Options.Ungrouped != nil {
			values = append(values, *s.Options.Ungrouped...)
		}
		if s.Options.Grouped != nil {
			for _, g := range *s.Options.Grouped {
				values = append(values, g.Options...)
			}
		}
		for _, v := range values {
			modes = append(modes, string(v.Value))
		}
		return string(s.Id), modes
	}
	return "", nil
}

// selectAskMode puts the session in the mode that asks CueFlow for permission. CueFlow's policy only
// sees what the agent asks about, and an agent may start in a mode that decides by itself
// (claude-agent-acp starts in "auto" since 0.120, codex-acp in "agent"), so the mode is always set,
// whatever the agent says it is in. An agent that offers no such mode (OpenCode, Goose) keeps its own.
func selectAskMode(ctx context.Context, conn *acp.ClientSideConnection, sess acp.NewSessionResponse, allowHost bool) error {
	var offered []string
	if sess.Modes != nil {
		for _, m := range sess.Modes.AvailableModes {
			offered = append(offered, string(m.Id))
		}
	}
	option, optionModes := modeOption(sess.ConfigOptions)
	for _, mode := range askModes(allowHost) {
		if slices.Contains(offered, mode) {
			_, err := conn.SetSessionMode(ctx, acp.SetSessionModeRequest{SessionId: sess.SessionId, ModeId: acp.SessionModeId(mode)})
			return err
		}
		if slices.Contains(optionModes, mode) {
			_, err := conn.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
				ConfigId: acp.SessionConfigId(option), SessionId: sess.SessionId, Value: acp.SessionConfigValueId(mode)}})
			return err
		}
	}
	return nil
}

type Result struct {
	// AgentName is "name version" as reported by the agent on initialize.
	AgentName  string
	StopReason acp.StopReason
	FinalText  string
	// Refused is the last action CueFlow refused, if the agent said nothing after it.
	Refused   string
	ToolCalls int
	Usage     *acp.Usage
	// Err is a failure with the step and hints already in the message.
	Err      error
	TimedOut bool
	// Canceled means ctx ended before the agent finished.
	Canceled bool
	// Killed means the prompt failed because a signal from outside ended the agent process.
	Killed bool
	// Effort is the level the agent confirmed for Params.Effort; "" when none was set.
	Effort string
	// Permanent means Err is one a retry would hit again: a model or effort the agent doesn't offer.
	Permanent bool
}

// claudeEffortEnv is Claude Code's effort variable. It wins over the level set on the session, while
// claude-agent-acp still confirms the one set, so a run with an effort doesn't pass it on.
const claudeEffortEnv = "CLAUDE_CODE_EFFORT_LEVEL"

// Run drives the agent to completion, cancellation or timeout. It always returns a Result.
func Run(ctx context.Context, p Params) Result {
	var res Result
	dir := p.Dir
	if dir == "" {
		var err error
		if dir, err = os.MkdirTemp("", "cueflow-agent-*"); err != nil {
			res.Err = err
			return res
		}
		defer os.RemoveAll(dir)
	}

	timeout := p.Launch.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Minute
	}
	effort := strings.TrimSpace(p.Effort)
	if effort != "" {
		p.Launch.Unset = append(slices.Clone(p.Launch.Unset), claudeEffortEnv)
	}
	client := &client{sink: p.Sink, allowWeb: p.AllowWeb, allowHost: p.AllowHost}
	proc, err := acpx.Start(p.Launch, dir, client)
	if err != nil {
		res.Err = err
		return res
	}
	defer proc.Close(5 * time.Second)
	fail := func(step string, err error) {
		res.Permanent = errors.Is(err, ErrNotOffered)
		msg := fmt.Sprintf("%s: %v", step, err)
		if strings.Contains(strings.ToLower(err.Error()), "auth") {
			if p.CredentialHint != "" {
				msg += " — " + p.CredentialHint
			} else {
				msg += " — check the credentials on the runtime connector"
			}
		}
		if tail := proc.Stderr(); tail != "" {
			msg += " — agent stderr: " + clip(tail, 600)
		}
		res.Err = fmt.Errorf("%s", msg)
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	init, err := acpx.Handshake(runCtx, proc.Conn)
	if err != nil {
		fail("ACP initialize", err)
		return res
	}
	if init.AgentInfo != nil {
		res.AgentName = strings.TrimSpace(init.AgentInfo.Name + " " + init.AgentInfo.Version)
	}
	if p.AuthMethod != "" {
		if _, err := proc.Conn.Authenticate(runCtx, acp.AuthenticateRequest{MethodId: acp.AuthMethodId(p.AuthMethod)}); err != nil {
			fail("ACP authenticate", err)
			return res
		}
	}
	var server acp.McpServer
	if init.AgentCapabilities.McpCapabilities.Http {
		server = acp.McpServer{Http: &acp.McpServerHttpInline{Type: "http", Name: ServerName, Url: p.MCPURL, Headers: []acp.HttpHeader{}}}
	} else {
		// Every ACP agent supports stdio MCP; bridge it to the HTTP endpoint.
		exe, _ := os.Executable()
		server = acp.McpServer{Stdio: &acp.McpServerStdio{Name: ServerName, Command: exe, Args: []string{"mcp-bridge", p.MCPURL}, Env: []acp.EnvVariable{}}}
	}
	sess, err := proc.Conn.NewSession(runCtx, acp.NewSessionRequest{Cwd: dir, McpServers: []acp.McpServer{server}})
	if err != nil {
		fail("ACP session/new", err)
		return res
	}
	client.setSession(string(sess.SessionId))
	opts := sess.ConfigOptions
	if m := strings.TrimSpace(p.Model); m != "" {
		updated, err := selectModel(runCtx, proc.Conn, sess, m)
		if err != nil {
			fail("select model", err)
			return res
		}
		if len(updated) > 0 {
			opts = updated
		}
	}
	// The levels are those of the model just set.
	if effort != "" {
		if res.Effort, err = selectEffort(runCtx, proc.Conn, sess.SessionId, opts, effort); err != nil {
			fail("select effort", err)
			return res
		}
	}
	// After the model, which can change the mode. Without it the sandbox policy may never be asked, so
	// a failure ends the run before the agent gets the prompt.
	if err := selectAskMode(runCtx, proc.Conn, sess, p.AllowHost); err != nil {
		fail("select the permission mode that asks CueFlow", err)
		return res
	}

	type result struct {
		resp acp.PromptResponse
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := proc.Conn.Prompt(context.WithoutCancel(runCtx), acp.PromptRequest{SessionId: sess.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(hostPrompt(p.Prompt, p.AllowHost))}})
		done <- result{resp, err}
	}()

	cancelled := false
	cancelSession := func() {
		if !cancelled {
			cancelled = true
			_ = proc.Conn.Cancel(context.WithoutCancel(runCtx), acp.CancelNotification{SessionId: sess.SessionId})
		}
	}
	var r result
wait:
	for {
		select {
		case r = <-done:
			break wait
		case <-p.Ended:
			cancelSession()
			select {
			case r = <-done:
			case <-time.After(15 * time.Second):
			}
			break wait
		case <-runCtx.Done():
			res.TimedOut = ctx.Err() == nil
			cancelSession()
			select {
			case r = <-done:
			case <-time.After(15 * time.Second):
			}
			break wait
		case <-proc.Exited():
			r = result{err: fmt.Errorf("agent process exited")}
			break wait
		}
	}
	client.flush(ctx)
	res.ToolCalls = client.toolCalls()
	res.Usage = r.resp.Usage
	res.StopReason = r.resp.StopReason
	res.FinalText, res.Refused = client.final()
	switch {
	case ctx.Err() != nil:
		res.Canceled = true
	case res.TimedOut:
	case r.err != nil:
		fail("ACP prompt", r.err)
		select {
		case <-proc.Conn.Done(): // the agent closed its output: give it a moment to exit and say why
			select {
			case <-proc.Exited():
			case <-time.After(2 * time.Second):
			}
		default:
		}
		res.Killed = proc.Signaled()
	}
	return res
}

// client handles agent->client traffic for one run: it streams the agent's messages and tool
// activity to the sink and decides permission requests.
type client struct {
	acpx.RejectingClient
	sink      Sink
	allowWeb  bool
	allowHost bool

	mu      sync.Mutex
	session string
	text    strings.Builder // current unflushed agent message
	last    string          // last flushed agent message (the result on end_turn)
	calls   int
	tools   map[acp.ToolCallId]toolCall
	refused string // title of the last refused action
}

func (a *client) setSession(id string) {
	a.mu.Lock()
	a.session = id
	a.mu.Unlock()
}

func (a *client) toolCalls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

// final returns the agent's last message, and the last action it was refused if it said nothing since.
func (a *client) final() (text, refused string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.last != "" {
		return a.last, ""
	}
	return "", a.refused
}

// flush writes buffered agent text to the sink as one message.
func (a *client) flush(ctx context.Context) {
	a.mu.Lock()
	text := strings.TrimSpace(a.text.String())
	a.text.Reset()
	if text != "" {
		a.last = text
	}
	a.mu.Unlock()
	if text != "" {
		a.sink.Say(ctx, "message", text, nil)
	}
}

// toolCall is what the agent has told about one of its tool calls. The title is only for people: an
// agent may put a shell command there word for word, so it can say anything the model likes.
type toolCall struct {
	name, title string
	kind        acp.ToolKind
	input       json.RawMessage
}

var (
	// ownName is a CueFlow tool's name: Claude Code "mcp__cueflow__add_comment", OpenCode "cueflow_add_comment".
	ownName = regexp.MustCompile(`^(?:mcp__cueflow__|cueflow_)[A-Za-z0-9_-]+$`)
	// ownTitle is how an agent that sends no tool name titles one: the server and a tool name, and nothing
	// else ("cueflow.add_comment"; Codex "cueflow: add_comment"; Goose "cueflow: add comment").
	ownTitle = regexp.MustCompile(`^(?:mcp__cueflow__|cueflow[._/]|cueflow: ?)[A-Za-z0-9_-]+(?: [A-Za-z0-9_-]+)*$`)
)

// isCueflow reports whether the call is to one of CueFlow's own tools, going by what the agent itself
// fills in rather than what the model wrote. A name decides alone. Google Antigravity has one name for
// all MCP tools and gives the server in the input, whose fields it checks. Without a name, Codex gives
// the server and tool in the input, where its shell has a command. Any other agent has only the title,
// which counts for a call of no particular kind; Goose appends an argument to it after " · ".
func (c toolCall) isCueflow() bool {
	var in struct {
		AntigravityServer string `json:"ServerName"`
		CodexServer       string `json:"server"`
		CodexTool         string `json:"tool"`
	}
	_ = json.Unmarshal(c.input, &in)
	switch {
	case c.name == "call_mcp_tool":
		return in.AntigravityServer == ServerName
	case c.name != "":
		return ownName.MatchString(c.name)
	case in.CodexServer == ServerName && c.title == ServerName+": "+in.CodexTool:
		return true
	}
	title, _, _ := strings.Cut(c.title, " · ")
	return (c.kind == "" || c.kind == acp.ToolKindOther) && ownTitle.MatchString(title)
}

// allowedTool decides whether a permission request is for one of CueFlow's own tools (or a
// harmless kind).
func allowedTool(c toolCall, allowWeb, allowHost bool) bool {
	return allowHost || // the machine's owner chose to let the agent work here
		c.isCueflow() || c.kind == acp.ToolKindThink || (allowWeb && c.kind == acp.ToolKindFetch)
}

// update merges what the agent now says about a call into what it said before, and returns it all.
func (a *client) update(id acp.ToolCallId, name, title acp.Patch[string], kind acp.Patch[acp.ToolKind], input acp.Patch[json.RawMessage]) toolCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.tools[id]
	if v, ok := name.Value(); ok && v != "" {
		c.name = v
	}
	if v, ok := title.Value(); ok && v != "" {
		c.title = v
	}
	if v, ok := kind.Value(); ok && v != "" {
		c.kind = v
	}
	if v, ok := input.Value(); ok && len(v) > 0 && string(v) != "null" {
		c.input = v
	}
	if a.tools == nil {
		a.tools = map[acp.ToolCallId]toolCall{}
	}
	a.tools[id] = c
	return c
}

func (a *client) SessionUpdate(ctx context.Context, n acp.SessionNotification) error {
	u := n.Update
	switch {
	case u.AgentMessageChunk != nil:
		if t := u.AgentMessageChunk.Content.Text; t != nil {
			a.mu.Lock()
			a.text.WriteString(t.Text)
			a.mu.Unlock()
		}
	case u.ToolCall != nil:
		a.flush(ctx)
		tc := u.ToolCall
		a.mu.Lock()
		a.calls++
		if a.tools == nil {
			a.tools = map[acp.ToolCallId]toolCall{}
		}
		call := toolCall{title: tc.Title, kind: tc.Kind, input: tc.RawInput}
		if tc.Name != nil {
			call.name = *tc.Name
		}
		a.tools[tc.ToolCallId] = call
		a.mu.Unlock()
		// CueFlow's own tools are logged by the MCP server; log only the agent's built-in tools.
		if !call.isCueflow() {
			a.sink.Say(ctx, "tool_call", "", map[string]any{
				"tool": tc.Title, "kind": string(tc.Kind), "arguments": tc.RawInput, "external": true})
		}
	case u.ToolCallUpdate != nil:
		tu := u.ToolCallUpdate
		call := a.update(tu.ToolCallId, tu.Name, tu.Title, tu.Kind, tu.RawInput)
		status, ok := tu.Status.Value()
		if !ok || (status != acp.ToolCallStatusCompleted && status != acp.ToolCallStatusFailed) {
			return nil
		}
		if call.isCueflow() {
			return nil
		}
		failed := status == acp.ToolCallStatusFailed
		a.sink.Say(ctx, "tool_result", clip(toolOutputText(tu), 2000),
			map[string]any{"tool": call.title, "is_error": failed, "external": true})
	}
	return nil
}

func toolOutputText(tu *acp.SessionToolCallUpdate) string {
	var parts []string
	content, _ := tu.Content.Value()
	for _, c := range content {
		if c.Content != nil && c.Content.Content.Text != nil {
			parts = append(parts, c.Content.Content.Text.Text)
		}
	}
	if raw, ok := tu.RawOutput.Value(); len(parts) == 0 && ok && len(raw) > 0 && string(raw) != "null" {
		return string(raw)
	}
	if len(parts) == 0 {
		status, _ := tu.Status.Value()
		return string(status)
	}
	return strings.Join(parts, "\n")
}

// RequestPermission is the external agent's sandbox policy: CueFlow's MCP tools are allowed (they
// carry their own checks and can never publish); web fetch/search and thinking are allowed when
// enabled; everything touching the host (shell, file reads/edits, deletes, moves) is refused, unless
// the machine's owner allowed it (allowHost).
func (a *client) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	call := a.update(p.ToolCall.ToolCallId, p.ToolCall.Name, p.ToolCall.Title, p.ToolCall.Kind, p.ToolCall.RawInput)
	if call.kind == "" {
		call.kind = acp.ToolKindOther
	}
	if allowedTool(call, a.allowWeb, a.allowHost) {
		if out, ok := acpx.AllowOutcome(p.Options); ok {
			return acp.RequestPermissionResponse{Outcome: out}, nil
		}
	}
	a.sink.System(ctx, fmt.Sprintf("Refused %q (%s) for the external agent: only CueFlow tools%s are permitted.",
		call.title, call.kind, map[bool]string{true: " and web fetch/search", false: ""}[a.allowWeb]))
	a.flush(ctx)
	a.mu.Lock()
	a.refused, a.last = call.title, "" // what it said before the refusal is not its result
	a.mu.Unlock()
	return acp.RequestPermissionResponse{Outcome: acpx.RejectOutcome(p.Options)}, nil
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if n > 0 && len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
