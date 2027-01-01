// Package connector is CueFlow's plugin system. Every integration - publishers (MCP servers),
// sources (RSS, IMAP), search engines, LLM providers and notifiers - is a connector type that
// registers a Spec (its config form) and a Factory. Adding an integration means adding one package
// under internal/connectors and blank-importing it from internal/connectors/all.
package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/guard"
	"github.com/j75689/cueflow/internal/llm"
)

type Kind string

const (
	KindPublisher Kind = "publisher"
	KindSource    Kind = "source"
	KindSearch    Kind = "search"
	KindLLM       Kind = "llm"
	KindNotifier  Kind = "notifier"
	// KindRuntime describes how to launch an external agent (spoken to over ACP) that can work
	// tasks instead of the built-in LLM loop.
	KindRuntime Kind = "runtime"
	// KindImage generates images from text prompts.
	KindImage Kind = "image"
	// KindTools is an external tool server (MCP) whose tools agents may use, per tool permissions.
	KindTools Kind = "tools"
	// KindAction carries out an approved deliverable (files it, sends it, publishes it...). Like a
	// publisher it is only reachable from the worker that holds the grant for that one item.
	KindAction Kind = "action"
)

func (k Kind) Valid() bool {
	switch k {
	case KindPublisher, KindSource, KindSearch, KindLLM, KindNotifier, KindRuntime, KindImage, KindTools, KindAction:
		return true
	}
	return false
}

// Instance is a configured, ready-to-use connector.
type Instance interface {
	// Test verifies connectivity and credentials.
	Test(ctx context.Context) (*TestResult, error)
}

type TestResult struct {
	OK      bool           `json:"ok"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

// Publisher hands an approved post to a social platform (directly or through a publisher MCP server).
// Implementations never need to check authorization themselves: Build wraps every publisher so
// Publish fails unless the context carries a dispatch grant for req.PostID (see package guard).
type Publisher interface {
	Instance
	Publish(ctx context.Context, req PublishRequest) (*PublishResult, error)
}

type PublishRequest struct {
	PostID    uuid.UUID
	Title     string
	Platforms []string
	Parts     []string // ordered thread parts; a single element for a plain post
	Hashtags  []string
	// Topic is a Threads topic tag and Link a URL shown as a link preview card; publishers
	// that have no such thing ignore them.
	Topic     string
	Link      string
	MediaURLs []string // absolute URLs
	// Media describes MediaURLs one to one, with the bytes of images CueFlow stores itself.
	Media       []MediaFile
	ScheduledAt *time.Time // nil = publish now
	// Accounts are the account IDs chosen for this post, for publishers whose Spec has Accounts.
	Accounts []string
	// Previous holds the external IDs recorded by an earlier, partly successful attempt, so a
	// retry can finish that attempt instead of publishing again.
	Previous map[string]string
}

type PublishResult struct {
	ExternalIDs map[string]string `json:"external_ids"` // platform -> post id
	Details     map[string]any    `json:"details,omitempty"`
}

// MediaFile is one attached image. Stored images (uploads and generated images) can be loaded
// directly, for publishers whose service cannot fetch CueFlow's URLs.
type MediaFile struct {
	URL    string
	Stored bool
	// Load returns the image bytes and MIME type; it is nil unless Stored.
	Load func(ctx context.Context) ([]byte, string, error)
}

// PartialError reports a publish that failed after something was created remotely (e.g. a post
// that reached some accounts but not all). The dispatch worker records ExternalIDs on the failed
// post and passes them back as PublishRequest.Previous on retry.
type PartialError struct {
	ExternalIDs map[string]string
	Err         error
}

func (e *PartialError) Error() string { return e.Err.Error() }
func (e *PartialError) Unwrap() error { return e.Err }

// Actor carries out an approved deliverable. Build wraps every action connector so Act fails
// unless the context carries the worker's grant for req.DeliverableID (see package guard).
type Actor interface {
	Instance
	Act(ctx context.Context, req ActRequest) (*ActResult, error)
}

// ActRequest is one approved deliverable handed to an action connector.
type ActRequest struct {
	DeliverableID uuid.UUID
	Kind          string
	Title         string
	Payload       json.RawMessage
	// Previous holds the external IDs recorded by an earlier, partly successful attempt, so a
	// retry can finish that attempt instead of acting twice.
	Previous map[string]string
}

// ActResult is what the action created or reported. ExternalIDs are kept on the deliverable for
// retries; Details is shown to the reviewer.
type ActResult struct {
	ExternalIDs map[string]string `json:"external_ids"`
	Details     map[string]any    `json:"details,omitempty"`
}

// AccountLister is implemented by publishers that post to individual accounts, so the review UI
// can offer them.
type AccountLister interface {
	ListAccounts(ctx context.Context) ([]Account, error)
}

type Account struct {
	ID       string `json:"id"`
	Platform string `json:"platform"`
	Name     string `json:"name"`
	// Tag is the service's label for the account, e.g. brand, personal or test.
	Tag string `json:"tag,omitempty"`
}

// Source produces raw material for the agent.
type Source interface {
	Instance
	Fetch(ctx context.Context, opts FetchOptions) ([]Item, error)
}

type FetchOptions struct {
	Since time.Time
	Limit int
}

type Item struct {
	ExternalID  string
	Title       string
	URL         string
	Author      string
	Content     string
	PublishedAt *time.Time
}

// Searcher answers ad-hoc web queries for the agent.
type Searcher interface {
	Instance
	Search(ctx context.Context, query string, limit int) ([]SearchResult, error)
}

type SearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
	Date    string `json:"date,omitempty"`
}

// LLM is a chat model provider.
type LLM interface {
	Instance
	llm.Chatter
}

// Notifier delivers messages to the operator (e.g. "3 drafts waiting for review").
type Notifier interface {
	Instance
	Notify(ctx context.Context, n Notification) error
}

type Notification struct {
	Subject string
	Text    string
	HTML    string
}

// Runtime launches an external agent process that speaks the Agent Client Protocol on stdio.
type Runtime interface {
	Instance
	Launch() RuntimeLaunch
}

type RuntimeLaunch struct {
	Command string
	Args    []string
	// Env is appended to the server's environment for the agent process (KEY=VALUE).
	Env []string
	// Unset names variables the agent process must not get, from the server's environment or from Env.
	Unset []string
	// Timeout bounds one agent run.
	Timeout time.Duration
	// Model, when set, is requested from the agent (if it supports choosing one).
	Model string
}

// ImageGenerator turns a text prompt into images.
type ImageGenerator interface {
	Instance
	GenerateImage(ctx context.Context, req ImageRequest) ([]Image, error)
}

type ImageRequest struct {
	Prompt string
	// Aspect is one of Aspects; providers map it to their nearest supported size.
	Aspect string
	// N is how many images to make (at least 1).
	N int
}

type Image struct {
	Data     []byte
	MimeType string
	// RevisedPrompt is the prompt the provider actually used, when it rewrites prompts.
	RevisedPrompt string
}

// Aspects are the aspect ratios CueFlow asks for, portrait-first for social feeds.
var Aspects = []string{"1:1", "4:5", "3:4", "9:16", "16:9", "4:3"}

// ToolProvider exposes an external server's tools to agents. Which tools an agent may call, and
// whether a human approves each call first, is decided by the connector's tool permissions.
type ToolProvider interface {
	Instance
	ExternalTools(ctx context.Context) ([]ExternalTool, error)
	// CallTool runs a tool; isError reports a tool-level failure the agent should read.
	CallTool(ctx context.Context, name string, args json.RawMessage) (text string, isError bool, err error)
}

type ExternalTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
	ReadOnly    bool           `json:"read_only"`   // the server says it changes nothing
	Destructive bool           `json:"destructive"` // the server says it may delete or overwrite
}

// Tool permissions.
const (
	PermAllow = "allow" // agents call it directly
	PermAsk   = "ask"   // each call waits for a human to approve it
	PermDeny  = "deny"  // agents never see it
)

var (
	readName  = regexp.MustCompile(`(?i)^(get|list|search|find|read|fetch|query|lookup|describe|count|view|show|retrieve|browse)([_-]|[A-Z]|$)`)
	riskyName = regexp.MustCompile(`(?i)(post|publish|tweet|send|email|mail|message|delete|remove|drop|destroy|purge|pay|charge|transfer|refund|deploy|merge|invite|share)`)
)

// DefaultPermission is the permission a tool gets until the operator chooses one: read-only
// tools are allowed, everything else asks first.
func DefaultPermission(t ExternalTool) string {
	if t.Destructive || riskyName.MatchString(t.Name) {
		return PermAsk
	}
	if t.ReadOnly || readName.MatchString(t.Name) {
		return PermAllow
	}
	return PermAsk
}

// RiskyTool flags tools that may publish, message people, delete data or move money; the UI
// warns before allowing them without approval.
func RiskyTool(t ExternalTool) bool { return t.Destructive || riskyName.MatchString(t.Name) }

// ValidPermission reports whether p is allow, ask or deny.
func ValidPermission(p string) bool { return p == PermAllow || p == PermAsk || p == PermDeny }

// UnsafeToolChars matches runs of characters a tool name may not contain.
var UnsafeToolChars = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// ToolPrefix is what agents see a tool server's tool names start with, before "__": the server's
// name lower-cased, unsafe characters replaced, at most 20 characters, "mcp" if nothing is left.
func ToolPrefix(name string) string {
	prefix := strings.Trim(strings.ToLower(UnsafeToolChars.ReplaceAllString(name, "_")), "_")
	if len(prefix) > 20 {
		prefix = prefix[:20]
	}
	if prefix == "" {
		prefix = "mcp"
	}
	return prefix
}

// ToolLister is implemented by MCP-backed connectors so the UI can show their tools.
type ToolLister interface {
	ListTools(ctx context.Context) ([]ToolInfo, error)
}

type ToolInfo struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	AgentAllowed bool   `json:"agent_allowed"`
	Reason       string `json:"reason,omitempty"`
}

// StateStore lets a connector persist a small cursor (e.g. IMAP UIDVALIDITY/last UID).
type StateStore interface {
	Load(ctx context.Context) (map[string]any, error)
	Save(ctx context.Context, state map[string]any) error
}

// Env is what the host provides to a connector instance.
type Env struct {
	ID         uuid.UUID
	Name       string
	Logger     *slog.Logger
	HTTPClient *http.Client
	State      StateStore
}

// defaultHTTPClient is the client of instances built without one. It is shared, so that the clients
// derived from it (llm.HTTPClient) are too.
var defaultHTTPClient = &http.Client{Timeout: 60 * time.Second}

type Factory func(cfg Config, env Env) (Instance, error)

type registration struct {
	spec    Spec
	factory Factory
}

var (
	mu       sync.RWMutex
	registry = map[string]registration{}
)

// Register adds a connector type. It panics on programmer errors (duplicate type, bad kind),
// which surface at startup because registration happens in init().
func Register(spec Spec, f Factory) {
	mu.Lock()
	defer mu.Unlock()
	if spec.Type == "" || !spec.Kind.Valid() || f == nil {
		panic(fmt.Sprintf("connector: invalid registration %q (kind %q)", spec.Type, spec.Kind))
	}
	if _, dup := registry[spec.Type]; dup {
		panic(fmt.Sprintf("connector: type %q registered twice", spec.Type))
	}
	registry[spec.Type] = registration{spec: spec, factory: f}
}

func Lookup(typ string) (Spec, bool) {
	mu.RLock()
	defer mu.RUnlock()
	r, ok := registry[typ]
	return r.spec, ok
}

// Specs returns every registered type ordered by kind, then name.
func Specs() []Spec {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Spec, 0, len(registry))
	for _, r := range registry {
		out = append(out, r.spec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Build instantiates a connector from its merged (config + decrypted secrets) settings.
func Build(typ string, cfg Config, env Env) (Instance, error) {
	mu.RLock()
	r, ok := registry[typ]
	mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("connector: unknown type %q", typ)
	}
	cfg = r.spec.WithDefaults(cfg)
	if err := r.spec.Validate(cfg); err != nil {
		return nil, err
	}
	if env.Logger == nil {
		env.Logger = slog.Default()
	}
	if env.HTTPClient == nil {
		env.HTTPClient = defaultHTTPClient
	}
	env.Logger = env.Logger.With("connector", env.Name, "type", typ)
	inst, err := r.factory(cfg, env)
	if err != nil {
		return nil, err
	}
	if err := checkKind(r.spec.Kind, inst); err != nil {
		return nil, fmt.Errorf("connector %q: %w", typ, err)
	}
	if p, ok := inst.(Publisher); ok && r.spec.Kind == KindPublisher {
		return &guardedPublisher{Publisher: p}, nil
	}
	if a, ok := inst.(Actor); ok && r.spec.Kind == KindAction {
		return &guardedActor{Actor: a}, nil
	}
	return inst, nil
}

func checkKind(k Kind, inst Instance) error {
	var ok bool
	switch k {
	case KindPublisher:
		_, ok = inst.(Publisher)
	case KindSource:
		_, ok = inst.(Source)
	case KindSearch:
		_, ok = inst.(Searcher)
	case KindLLM:
		_, ok = inst.(LLM)
	case KindNotifier:
		_, ok = inst.(Notifier)
	case KindRuntime:
		_, ok = inst.(Runtime)
	case KindImage:
		_, ok = inst.(ImageGenerator)
	case KindTools:
		_, ok = inst.(ToolProvider)
	case KindAction:
		_, ok = inst.(Actor)
	}
	if !ok {
		return fmt.Errorf("instance does not implement the %s interface", k)
	}
	return nil
}

// guardedPublisher is the single choke point for FR-4.2.
type guardedPublisher struct {
	Publisher
}

func (g *guardedPublisher) Publish(ctx context.Context, req PublishRequest) (*PublishResult, error) {
	if err := guard.CheckPublish(ctx, req.PostID); err != nil {
		return nil, err
	}
	return g.Publisher.Publish(ctx, req)
}

// ListTools forwards to the wrapped publisher when it is MCP-backed.
func (g *guardedPublisher) ListTools(ctx context.Context) ([]ToolInfo, error) {
	if tl, ok := g.Publisher.(ToolLister); ok {
		return tl.ListTools(ctx)
	}
	return nil, fmt.Errorf("connector does not expose tools")
}

// Close forwards to the wrapped publisher when it holds resources.
// ListAccounts passes through to publishers that post to individual accounts. Listing accounts
// publishes nothing, so it needs no grant.
func (g *guardedPublisher) ListAccounts(ctx context.Context) ([]Account, error) {
	if al, ok := g.Publisher.(AccountLister); ok {
		return al.ListAccounts(ctx)
	}
	return nil, fmt.Errorf("connector does not post to individual accounts")
}

func (g *guardedPublisher) Close() error {
	if c, ok := g.Publisher.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}

// guardedActor is the choke point for action connectors: the same rule as publishing.
type guardedActor struct {
	Actor
}

func (g *guardedActor) Act(ctx context.Context, req ActRequest) (*ActResult, error) {
	if err := guard.CheckPublish(ctx, req.DeliverableID); err != nil {
		return nil, err
	}
	return g.Actor.Act(ctx, req)
}

func (g *guardedActor) ListTools(ctx context.Context) ([]ToolInfo, error) {
	if tl, ok := g.Actor.(ToolLister); ok {
		return tl.ListTools(ctx)
	}
	return nil, fmt.Errorf("connector does not expose tools")
}

func (g *guardedActor) Close() error {
	if c, ok := g.Actor.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}
