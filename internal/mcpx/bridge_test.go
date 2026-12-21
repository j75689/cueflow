package mcpx

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// With MCPX_TEST_BRIDGE set, the test binary is `cueflow mcp-bridge` to that URL, so a test can
// launch the bridge on stdio as an agent does.
func TestMain(m *testing.M) {
	if url := os.Getenv("MCPX_TEST_BRIDGE"); url != "" {
		if err := Bridge(context.Background(), url); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// The bridge serves each tool as the remote server lists it, _meta included, so CueFlow's alwaysLoad
// reaches an agent that only launches stdio servers.
func TestBridgeKeepsToolMeta(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "1"}, nil)
	noop := func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	}
	srv.AddTool(&mcp.Tool{Name: "builtin", InputSchema: map[string]any{"type": "object"}, Meta: mcp.Meta{"anthropic/alwaysLoad": true}}, noop)
	srv.AddTool(&mcp.Tool{Name: "connector", InputSchema: map[string]any{"type": "object"}}, noop)
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	ts := httptest.NewServer(h)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "MCPX_TEST_BRIDGE="+ts.URL)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]mcp.Meta{}
	for _, tl := range list.Tools {
		got[tl.Name] = tl.Meta
	}
	if len(got) != 2 || got["builtin"]["anthropic/alwaysLoad"] != true {
		t.Fatalf("tools through the bridge: %v", got)
	}
	if _, has := got["connector"]["anthropic/alwaysLoad"]; has {
		t.Fatalf("connector tool gained alwaysLoad: %v", got)
	}
}
