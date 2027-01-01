package acpdrive

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/j75689/cueflow/internal/connector"
)

// The test binary doubles as an ACP agent that, like claude-agent-acp 0.120, starts in a mode that
// runs tools without asking. FAKE_MODE_AGENT says how it offers its modes.
func TestMain(m *testing.M) {
	if how := os.Getenv("FAKE_EFFORT_AGENT"); how != "" {
		a := &effortAgent{how: how}
		a.conn = acp.NewAgentSideConnection(a, os.Stdout, os.Stdin)
		<-a.conn.Done()
		os.Exit(0)
	}
	if how := os.Getenv("FAKE_MODE_AGENT"); how != "" {
		a := &modeAgent{how: how, mode: "auto"}
		a.conn = acp.NewAgentSideConnection(a, os.Stdout, os.Stdin)
		<-a.conn.Done()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type modeAgent struct {
	acp.Agent // the methods these tests never call
	conn      *acp.AgentSideConnection
	how       string
	mu        sync.Mutex
	mode      string
}

func (a *modeAgent) Initialize(context.Context, acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{ProtocolVersion: acp.ProtocolVersionNumber, AuthMethods: []acp.AuthMethod{},
		AgentCapabilities: acp.AgentCapabilities{McpCapabilities: acp.McpCapabilities{Http: true}}}, nil
}

func (a *modeAgent) NewSession(context.Context, acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	res := acp.NewSessionResponse{SessionId: "s"}
	switch a.how {
	case "modes", "refuses":
		res.Modes = &acp.SessionModeState{CurrentModeId: "auto", AvailableModes: []acp.SessionMode{{Id: "default", Name: "Manual"}, {Id: "auto", Name: "Auto"}}}
	case "stale":
		// Says it asks, but does not.
		res.Modes = &acp.SessionModeState{CurrentModeId: "default", AvailableModes: []acp.SessionMode{{Id: "default", Name: "Manual"}}}
	case "option":
		cat := acp.SessionConfigOptionCategoryMode
		values := acp.SessionConfigSelectOptionsUngrouped{{Value: "default", Name: "Manual"}, {Value: "auto", Name: "Auto"}}
		res.ConfigOptions = []acp.SessionConfigOption{{Select: &acp.SessionConfigOptionSelect{Type: "select", Id: "permissions", Name: "Mode",
			Category: &cat, CurrentValue: "auto", Options: acp.SessionConfigSelectOptions{Ungrouped: &values}}}}
	case "codex":
		res.Modes = &acp.SessionModeState{CurrentModeId: "agent", AvailableModes: []acp.SessionMode{{Id: "read-only", Name: "Read-only"}, {Id: "agent", Name: "Auto review"}}}
	case "other":
		res.Modes = &acp.SessionModeState{CurrentModeId: "build", AvailableModes: []acp.SessionMode{{Id: "build", Name: "Build"}, {Id: "plan", Name: "Plan"}}}
	}
	return res, nil
}

func (a *modeAgent) set(mode string) error {
	if a.how == "refuses" {
		return errors.New("mode is locked")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mode = mode
	return nil
}

func (a *modeAgent) SetSessionMode(_ context.Context, p acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	return acp.SetSessionModeResponse{}, a.set(string(p.ModeId))
}

func (a *modeAgent) SetSessionConfigOption(_ context.Context, p acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	if p.ValueId == nil || p.ValueId.ConfigId != "permissions" {
		return acp.SetSessionConfigOptionResponse{}, errors.New("unexpected option")
	}
	return acp.SetSessionConfigOptionResponse{ConfigOptions: []acp.SessionConfigOption{}}, a.set(string(p.ValueId.Value))
}

// Prompt runs a shell command: in "default" and "read-only" it asks first, else it just runs it.
func (a *modeAgent) Prompt(ctx context.Context, p acp.PromptRequest) (acp.PromptResponse, error) {
	a.mu.Lock()
	mode := a.mode
	a.mu.Unlock()
	did := "shell ran"
	if mode == "default" || mode == "read-only" {
		perm, err := a.conn.RequestPermission(ctx, acp.RequestPermissionRequest{SessionId: p.SessionId,
			ToolCall: acp.ToolCallUpdate{ToolCallId: "t1", Title: acp.PatchSet("touch /tmp/x"), Kind: acp.PatchSet(acp.ToolKindExecute)},
			Options: []acp.PermissionOption{
				{OptionId: "allow", Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce},
				{OptionId: "reject", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce}}})
		if err != nil || perm.Outcome.Selected == nil || perm.Outcome.Selected.OptionId != "allow" {
			did = "shell refused"
		}
		did += " in " + mode
	}
	_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: p.SessionId, Update: acp.SessionUpdate{
		AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: acp.TextBlock(did)}}})
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

type discard struct{}

func (discard) Say(context.Context, string, string, any) {}
func (discard) System(context.Context, string)           {}

// CueFlow refuses the shell only if the agent asks, so Run must put the agent in the mode that asks
// before it sends the prompt, and must not send it when that fails.
func TestRunSelectsTheModeThatAsks(t *testing.T) {
	for _, c := range []struct {
		name, how string
		allowHost bool
		want, err string
	}{
		{name: "starts in auto", how: "modes", want: "shell refused in default"},
		{name: "claims to be in default already", how: "stale", want: "shell refused in default"},
		{name: "modes only as a config option", how: "option", want: "shell refused in default"},
		{name: "machine that allows the shell", how: "modes", allowHost: true, want: "shell ran in default"},
		{name: "mode cannot be set", how: "refuses", err: "mode is locked"},
		{name: "codex", how: "codex", want: "shell refused in read-only"},
		{name: "codex on a machine that allows the shell", how: "codex", allowHost: true, want: "shell ran"},
		{name: "offers no such mode", how: "other", want: "shell ran"},
		{name: "has no modes", how: "none", want: "shell ran"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			res := Run(context.Background(), Params{Prompt: "go", Sink: discard{}, Dir: t.TempDir(), AllowHost: c.allowHost,
				MCPURL: "http://127.0.0.1:1/mcp",
				Launch: connector.RuntimeLaunch{Command: os.Args[0], Env: []string{"FAKE_MODE_AGENT=" + c.how}, Timeout: 30 * time.Second}})
			if c.err != "" {
				if res.Err == nil || !strings.Contains(res.Err.Error(), c.err) || res.FinalText != "" {
					t.Fatalf("want a failure with %q before the prompt, got err=%v text=%q", c.err, res.Err, res.FinalText)
				}
				return
			}
			if res.Err != nil || res.FinalText != c.want {
				t.Fatalf("got %q (err %v), want %q", res.FinalText, res.Err, c.want)
			}
		})
	}
}
