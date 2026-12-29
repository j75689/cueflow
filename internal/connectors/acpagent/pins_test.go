package acpagent

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// pins.txt is the one place the adapter versions are written; these tests fail when a copy drifts from it.

var semver = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func TestPinsFile(t *testing.T) {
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
	if !strings.Contains(string(b), "internal/connectors/acpagent/pins.txt") {
		t.Error("the Dockerfile does not install the adapters from pins.txt")
	}
	if m := regexp.MustCompile(`(claude-agent-acp|codex-acp)@[0-9]`).FindString(string(b)); m != "" {
		t.Errorf("the Dockerfile pins %s itself; the version belongs in pins.txt", m)
	}
}
