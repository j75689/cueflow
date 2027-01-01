package acpdrive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/j75689/cueflow/internal/connector"
)

// effortAgent offers a model, a mode and, like claude-agent-acp, effort levels that depend on the
// model: "opus" has low to max, "haiku" none. A new session starts on sonnet (low, medium, high).
// Its answer lists the options set, in order, and Claude Code's effort variable if it has one. FAKE_EFFORT_AGENT="quiet" answers a set with no
// options, so the value set is all there is to confirm. "clamp" confirms low whatever is set, and
// "refuse" fails the request that sets the effort.
type effortAgent struct {
	acp.Agent
	conn *acp.AgentSideConnection
	how  string
	mu   sync.Mutex
	set  []string
}

func selectOpt(id string, cat acp.SessionConfigOptionCategory, current string, values ...string) acp.SessionConfigOption {
	list := acp.SessionConfigSelectOptionsUngrouped{}
	for _, v := range values {
		list = append(list, acp.SessionConfigSelectOption{Value: acp.SessionConfigValueId(v), Name: strings.ToUpper(v[:1]) + v[1:]})
	}
	return acp.SessionConfigOption{Select: &acp.SessionConfigOptionSelect{Type: "select", Id: acp.SessionConfigId(id), Name: id,
		Category: &cat, CurrentValue: acp.SessionConfigValueId(current), Options: acp.SessionConfigSelectOptions{Ungrouped: &list}}}
}

func effortOptions(model, effort string) []acp.SessionConfigOption {
	opts := []acp.SessionConfigOption{
		selectOpt("model", acp.SessionConfigOptionCategoryModel, model, "sonnet", "opus", "haiku"),
		selectOpt("mode", acp.SessionConfigOptionCategoryMode, "auto", "default", "auto"),
	}
	switch model {
	case "sonnet":
		opts = append(opts, selectOpt("effort", acp.SessionConfigOptionCategoryThoughtLevel, cmpOr(effort, "high"), "low", "medium", "high"))
	case "opus":
		opts = append(opts, selectOpt("effort", acp.SessionConfigOptionCategoryThoughtLevel, cmpOr(effort, "high"), "low", "medium", "high", "xhigh", "max"))
	}
	return opts
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (a *effortAgent) Initialize(context.Context, acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{ProtocolVersion: acp.ProtocolVersionNumber, AuthMethods: []acp.AuthMethod{},
		AgentCapabilities: acp.AgentCapabilities{McpCapabilities: acp.McpCapabilities{Http: true}}}, nil
}

func (a *effortAgent) NewSession(context.Context, acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	return acp.NewSessionResponse{SessionId: "s", ConfigOptions: effortOptions("sonnet", "")}, nil
}

func (a *effortAgent) SetSessionConfigOption(_ context.Context, p acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	if p.ValueId == nil {
		return acp.SetSessionConfigOptionResponse{}, errors.New("unexpected request")
	}
	if a.how == "refuse" && p.ValueId.ConfigId == "effort" {
		return acp.SetSessionConfigOptionResponse{}, errors.New("effort is busy")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.set = append(a.set, fmt.Sprintf("%s=%s", p.ValueId.ConfigId, p.ValueId.Value))
	if a.how == "quiet" {
		return acp.SetSessionConfigOptionResponse{ConfigOptions: []acp.SessionConfigOption{}}, nil
	}
	model, effort := "sonnet", ""
	for _, s := range a.set {
		k, v, _ := strings.Cut(s, "=")
		switch k {
		case "model":
			model = v
		case "effort":
			effort = v
		}
	}
	if a.how == "clamp" && effort != "" {
		effort = "low"
	}
	return acp.SetSessionConfigOptionResponse{ConfigOptions: effortOptions(model, effort)}, nil
}

func (a *effortAgent) Prompt(ctx context.Context, p acp.PromptRequest) (acp.PromptResponse, error) {
	a.mu.Lock()
	said := strings.Join(a.set, " ")
	a.mu.Unlock()
	if v, ok := os.LookupEnv(claudeEffortEnv); ok {
		said += " env=" + v
	}
	_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: acp.SessionUpdate{
		AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: acp.TextBlock(said)}}})
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

// The effort is set after the model, from the levels of that model, and before the mode that asks
// (the last step). Blank sets nothing. A level the model doesn't offer, or a model with no levels,
// fails before the prompt, and no other level is set instead. So does an agent that confirms another
// level than the one set. Those fail the same way on every run, so the result says they are
// permanent; a set request that fails may pass on a retry, so it is not.
func TestRunSelectsTheEffort(t *testing.T) {
	for _, c := range []struct {
		name, how, model, effort string
		env                      []string
		set, confirmed, err      string
		transient                bool
	}{
		{name: "blank", model: "opus", set: "model=opus mode=default"},
		{name: "blank keeps Claude Code's own variable", env: []string{claudeEffortEnv + "=high"}, set: "mode=default env=high"},
		{name: "an effort drops it", effort: "low", env: []string{claudeEffortEnv + "=high"}, set: "effort=low mode=default", confirmed: "low"},
		{name: "blank on a model without levels", model: "haiku", set: "model=haiku mode=default"},
		{name: "a level of the model set", model: "opus", effort: "max", set: "model=opus effort=max mode=default", confirmed: "max"},
		{name: "any case", model: "opus", effort: "XHigh", set: "model=opus effort=xhigh mode=default", confirmed: "xhigh"},
		{name: "no model: the session's levels", effort: "low", set: "effort=low mode=default", confirmed: "low"},
		// A model set that answers no options leaves the session's levels, and the value set is the one confirmed.
		{name: "confirmed by the value set", how: "quiet", model: "opus", effort: "medium", set: "model=opus effort=medium mode=default", confirmed: "medium"},
		{name: "a level of another model", model: "sonnet", effort: "max", err: `effort "max" is not offered by this agent for this model; available: low, medium, high`},
		{name: "another level confirmed", how: "clamp", model: "opus", effort: "max", err: `effort "max" was set but the agent confirmed "low"`},
		{name: "a model without levels", model: "haiku", effort: "high", err: "this agent offers no effort setting for this model; leave Effort blank"},
		{name: "a model not offered", model: "gpt", effort: "high", err: `model "gpt" is not offered by this agent; available: sonnet, opus, haiku`},
		{name: "a failed set", how: "refuse", effort: "high", err: "select effort: ", transient: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			res := Run(context.Background(), Params{Prompt: "go", Sink: discard{}, Dir: t.TempDir(), MCPURL: "http://127.0.0.1:1/mcp",
				Model: c.model, Effort: c.effort,
				Launch: connector.RuntimeLaunch{Command: os.Args[0], Env: append(c.env, "FAKE_EFFORT_AGENT="+cmpOr(c.how, "yes")), Timeout: 30 * time.Second}})
			if c.err != "" {
				if res.Err == nil || !strings.Contains(res.Err.Error(), c.err) || res.FinalText != "" || res.Effort != "" || res.Permanent == c.transient {
					t.Fatalf("want a failure with %q before the prompt, permanent %v; got err=%v text=%q effort=%q permanent %v",
						c.err, !c.transient, res.Err, res.FinalText, res.Effort, res.Permanent)
				}
				return
			}
			if res.Err != nil || res.FinalText != c.set || res.Effort != c.confirmed {
				t.Fatalf("set %q, effort %q (err %v); want %q, %q", res.FinalText, res.Effort, res.Err, c.set, c.confirmed)
			}
		})
	}
}
