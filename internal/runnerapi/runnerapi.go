// Package runnerapi is the wire protocol between CueFlow and its Runners (HTTP + JSON under
// /api/runner/v1). The server stores a Job as a runner job's payload and a CompleteRequest as its
// result.
package runnerapi

import (
	"strings"

	"golang.org/x/mod/semver"
)

// ProtocolVersion is bumped on incompatible changes; the server answers 426 to older runners.
const ProtocolVersion = 1

// BasePath is where the runner API is mounted.
const BasePath = "/api/runner/v1"

// ClaimWait is the longest a claim request waits for work before answering 204.
const ClaimWait = 25 // seconds

// DefaultPollInterval is how long a runner waits between claims that found no work. It asks with Wait 0, so
// the server answers at once: a request held open is what Cloud Run bills, and a runner that long-polled kept
// the service billed around the clock. A job is picked up at most this much later.
const DefaultPollInterval = 20 // seconds

// ExpectedVersionHeader carries the server's version on register and claim answers, so a runner can tell it
// is out of date without a protocol change; runners that do not know it ignore it.
const ExpectedVersionHeader = "X-CueFlow-Expected-Version"

// UpdateHeader and UpdateIDHeader ask the runner to update itself to the server's version: claim answers carry
// them while an admin's request for this runner is pending. The value is always the server's own version, never
// a URL or a hash: the runner knows where its releases are and verifies what it downloads. Runners that do not
// know them ignore them.
const (
	UpdateHeader   = "X-CueFlow-Update"
	UpdateIDHeader = "X-CueFlow-Update-Id"
)

// Update states of a runner. Only the server sets UpdatePending; the runner reports the others to /update.
const (
	UpdatePending           = "pending"
	UpdateDownloading       = "downloading"
	UpdateDraining          = "draining"
	UpdateRestarting        = "restarting"
	UpdateUpdated           = "updated"
	UpdateRolledBack        = "rolled_back"
	UpdateRefused           = "refused"
	UpdateFailed            = "failed"
	UpdateImageUpdateNeeded = "image_update_needed"
)

// ReportableUpdateState reports whether a runner may report state.
func ReportableUpdateState(state string) bool {
	switch state {
	case UpdateDownloading, UpdateDraining, UpdateRestarting, UpdateUpdated, UpdateRolledBack, UpdateRefused,
		UpdateFailed, UpdateImageUpdateNeeded:
		return true
	}
	return false
}

// UpdateReport is what a runner tells the server about the update request RequestID (the UpdateIDHeader it was
// given); the server ignores a report for any other request than the runner's latest.
type UpdateReport struct {
	Protocol  int    `json:"protocol"`
	RequestID string `json:"request_id"`
	Target    string `json:"target"`
	State     string `json:"state"`
	// Error says why the update was refused, failed or rolled back.
	Error string `json:"error,omitempty"`
}

// CodeRunnerRevoked is the error code of the 401 a revoked or disabled runner gets; the runner then stops its
// agents. Servers before it sent "unauthorized", also when they only failed to look the token up, so a runner
// must not stop work on that.
const CodeRunnerRevoked = "runner_revoked"

// VersionStatus is how a runner's version compares with the one the server expects.
type VersionStatus string

const (
	VersionCurrent  VersionStatus = "current"
	VersionOutdated VersionStatus = "outdated"
	VersionNewer    VersionStatus = "newer"
	// VersionUnknown is a blank or unparsable version on either side: never reported as outdated.
	VersionUnknown VersionStatus = "unknown"
)

// CompareVersion compares a runner's version with the expected one by semver precedence ("1.2.3" and "v1.2.3"
// are the same; build metadata is ignored).
func CompareVersion(runner, expected string) VersionStatus {
	canon := func(v string) string {
		if v = strings.TrimSpace(v); v != "" && !strings.HasPrefix(v, "v") {
			v = "v" + v
		}
		return v
	}
	r, e := canon(runner), canon(expected)
	if !semver.IsValid(r) || !semver.IsValid(e) {
		return VersionUnknown
	}
	switch c := semver.Compare(r, e); {
	case c < 0:
		return VersionOutdated
	case c > 0:
		return VersionNewer
	}
	return VersionCurrent
}

type RegisterRequest struct {
	Token       string   `json:"token"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Platform    string   `json:"platform"`
	Labels      []string `json:"labels"`
	Concurrency int      `json:"concurrency"`
	Protocol    int      `json:"protocol"`
}

type RegisterResponse struct {
	RunnerID string   `json:"runner_id"`
	Token    string   `json:"token"`
	Name     string   `json:"name"`
	Labels   []string `json:"labels"`
}

type ClaimRequest struct {
	Protocol int `json:"protocol"`
	// Wait is how many seconds the server may hold the request for work to arrive, up to ClaimWait; 0 answers
	// at once. Absent means ClaimWait: the long poll of runners from before this field.
	Wait *int `json:"wait,omitempty"`
	// Version and Concurrency are the runner's build and how many jobs it runs at once; the server stores
	// them on every claim. Runners from before these fields leave them out and keep what is stored.
	Version     string `json:"version,omitempty"`
	Concurrency int    `json:"concurrency,omitempty"`
}

// Job is one unit of work for a runner.
type Job struct {
	ID     string `json:"id"`
	TaskID string `json:"task_id"`
	Title  string `json:"title"`
	// Preset names the agent CLI to launch ("claude-code", "codex", ...); the runner resolves it
	// to a command on its own machine and may refuse it.
	Preset string `json:"preset"`
	// Model is the model to ask the agent for (id or name); blank keeps the agent's default.
	Model string `json:"model,omitempty"`
	// Effort is the thinking effort to ask the agent for; blank keeps the agent's default. A runner
	// from before this field ignores it, and then reports no effort.
	Effort string `json:"effort,omitempty"`
	Prompt string `json:"prompt"`
	// MCPPath is CueFlow's per-run tool server; the runner prefixes the URL it registered with.
	MCPPath        string `json:"mcp_path"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	AllowWeb       bool   `json:"allow_web"`
}

// Event is something the agent did, to be shown in the task thread.
type Event struct {
	// Kind is "message", "tool_call", "tool_result" or "system".
	Kind    string `json:"kind"`
	Content string `json:"content"`
	Data    any    `json:"data,omitempty"`
}

type EventsRequest struct {
	Events []Event `json:"events"`
}

// JobStatus answers events and heartbeats; Cancel tells the runner to stop the agent.
type JobStatus struct {
	Cancel bool `json:"cancel"`
}

type CompleteRequest struct {
	// StopReason is the ACP stop reason ("end_turn", "cancelled", ...), empty on failure.
	StopReason string `json:"stop_reason"`
	FinalText  string `json:"final_text"`
	// Refused is the last action the runner refused, if the agent said nothing after it.
	Refused      string `json:"refused,omitempty"`
	AgentName    string `json:"agent_name"`
	ToolCalls    int    `json:"tool_calls"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	// Error is set when the agent could not run or failed.
	Error    string `json:"error"`
	TimedOut bool   `json:"timed_out"`
	Canceled bool   `json:"canceled"`
	// Effort is the level the agent confirmed for the job's effort (or the runner's pin); blank when
	// none was set, or from a runner before this field.
	Effort string `json:"effort,omitempty"`
	// Permanent means Error is one a retry would hit again (a model or effort the agent doesn't offer),
	// so the server doesn't auto-recover the run. A runner before this field leaves it out: retried.
	Permanent bool `json:"permanent,omitempty"`
}
