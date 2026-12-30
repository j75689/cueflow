package acpagent

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/j75689/cueflow/internal/connector"
)

// pins.txt is the one place the adapter versions are written; these tests fail when a copy drifts from it.

var semver = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// specLine is the exact line format: the Dockerfile, check-agent-pins.sh and the weekly schedule read
// the raw lines without trimming, so pins.txt is held to it rather than to what parsePins accepts.
var specLine = regexp.MustCompile(`^@[^@\s]+/[^@\s]+@[0-9]+\.[0-9]+\.[0-9]+$`)

func TestPinsFile(t *testing.T) {
	if strings.Contains(pinsFile, "\r") {
		t.Fatal("pins.txt has CRLF line endings; it must use LF")
	}
	seen := map[string]bool{}
	for i, line := range strings.Split(pinsFile, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !specLine.MatchString(line) {
			t.Errorf("pins.txt:%d: %q is not <package>@<x.y.z>", i+1, line)
			continue
		}
		pkg := line[:strings.LastIndex(line, "@")]
		if seen[pkg] {
			t.Errorf("pins.txt:%d: %s is pinned twice", i+1, pkg)
		}
		seen[pkg] = true
	}

	want := []string{"@agentclientprotocol/claude-agent-acp", "@agentclientprotocol/codex-acp", "@google/gemini-cli"}
	if len(pins) != len(want) {
		t.Fatalf("pins.txt has %d packages, want %d: %v", len(pins), len(want), pins)
	}
	for _, pkg := range want {
		spec, ok := pins[pkg]
		if !ok {
			t.Fatalf("pins.txt has no %s", pkg)
		}
		if v := strings.TrimPrefix(spec, pkg+"@"); !semver.MatchString(v) {
			t.Errorf("%s: version %q is not an exact x.y.z", pkg, v)
		}
	}
}

func TestPresetsUsePins(t *testing.T) {
	for name, pkg := range map[string]string{
		"claude-code": "@agentclientprotocol/claude-agent-acp",
		"codex":       "@agentclientprotocol/codex-acp",
		"gemini":      "@google/gemini-cli",
	} {
		if !strings.Contains(presets[name].command, " "+pins[pkg]) {
			t.Errorf("preset %s: command %q does not use %s", name, presets[name].command, pins[pkg])
		}
	}
	if got, want := presets["gemini"].command, "npx -y "+pins["@google/gemini-cli"]+" --acp"; got != want {
		t.Errorf("gemini command %q, want %q", got, want)
	}
}

func TestDocsFollowPins(t *testing.T) {
	spec := pins["@google/gemini-cli"]
	// Every mention, with or without a version, must be exactly the pinned spec.
	re := regexp.MustCompile(`@google/gemini-cli[^\s` + "`" + `]*`)
	for _, f := range []string{"../../../docs/runner-image.md", "../../../docs/zh-TW/runner-image.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		found := re.FindAllString(string(b), -1)
		if len(found) == 0 {
			t.Errorf("%s does not mention %s", f, spec)
		}
		for _, s := range found {
			if s != spec {
				t.Errorf("%s has %s, pins.txt has %s", f, s, spec)
			}
		}
	}
}

func TestDockerfileFollowsPins(t *testing.T) {
	b, err := os.ReadFile("../../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "COPY internal/connectors/acpagent/pins.txt ") {
		t.Error("the Dockerfile does not install the adapters from pins.txt")
	}
	if m := regexp.MustCompile(`(claude-agent-acp|codex-acp)@[0-9$]`).FindString(string(b)); m != "" {
		t.Errorf("the Dockerfile pins %s itself; the version belongs in pins.txt", m)
	}
}

// TestCheckAgentPinsScript runs scripts/check-agent-pins.sh against a fake docker that prints the
// pinned versions, with pins.txt variants the script must reject with a message.
func TestCheckAgentPinsScript(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not found")
	}
	script, err := os.ReadFile("../../../scripts/check-agent-pins.sh")
	if err != nil {
		t.Fatal(err)
	}
	fakeDocker := "#!/bin/sh\n# docker run --rm --entrypoint <bin> <image> --version\n" +
		"case \"$4\" in claude-agent-acp) echo 0.120.1;; codex-acp) echo '@agentclientprotocol/codex-acp 2.18.0';; esac\n"
	good := "# header\n@agentclientprotocol/claude-agent-acp@0.120.1\n@agentclientprotocol/codex-acp@2.18.0\n@google/gemini-cli@0.74.1\n"
	for name, tc := range map[string]struct{ pins, wantErr string }{
		"ok":            {good, ""},
		"crlf":          {strings.ReplaceAll(good, "\n", "\r\n"), "pins.txt has CRLF line endings"},
		"missing codex": {strings.Replace(good, "@agentclientprotocol/codex-acp@2.18.0\n", "", 1), "pins.txt has no @agentclientprotocol/codex-acp"},
		"other version": {strings.Replace(good, "@2.18.0", "@2.19.0", 1), "want 2.19.0"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for path, body := range map[string]string{
				"scripts/check-agent-pins.sh":           string(script),
				"internal/connectors/acpagent/pins.txt": tc.pins,
				"bin/docker":                            fakeDocker,
			} {
				p := filepath.Join(dir, path)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", filepath.Join(dir, "scripts/check-agent-pins.sh"), "img")
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(string(out), tc.wantErr) {
				t.Fatalf("want failure with %q, got err=%v\n%s", tc.wantErr, err, out)
			}
		})
	}
}

// A preset's adapter on PATH is used only when it is the pinned version: another one (a global install of its
// own) would break the tested pair of runner and adapters, so npx runs the pin instead. A changed binary is asked
// again.
func TestPresetBinaryOnlyWhenPinned(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	stub := func(name, prints string, mtime time.Time) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho '"+prints+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	command := func(preset string) string {
		t.Helper()
		inst, err := New(connector.Config{"preset": preset}, connector.Env{})
		if err != nil {
			t.Fatal(err)
		}
		return inst.(*Runtime).Launch().Command
	}
	claude, codex := pinVersion("@agentclientprotocol/claude-agent-acp"), pinVersion("@agentclientprotocol/codex-acp")
	t0 := time.Now().Add(-time.Hour)

	if got := command("claude-code"); got != "npx" {
		t.Errorf("no adapter on PATH: %q, want npx", got)
	}
	p := stub("claude-agent-acp", claude, t0)
	if got := command("claude-code"); got != p {
		t.Errorf("the pinned adapter on PATH: %q, want %q", got, p)
	}
	stub("claude-agent-acp", "0.0.1", t0.Add(time.Minute))
	if got := command("claude-code"); got != "npx" {
		t.Errorf("another version on PATH: %q, want npx", got)
	}
	p = stub("codex-acp", "@agentclientprotocol/codex-acp "+codex, t0)
	if got := command("codex"); got != p {
		t.Errorf("codex-acp prints its package too: %q, want %q", got, p)
	}
	stub("codex-acp", "@agentclientprotocol/codex-acp "+codex+".1", t0.Add(time.Minute))
	if got := command("codex"); got != "npx" {
		t.Errorf("a version that only starts with the pin: %q, want npx", got)
	}
}
