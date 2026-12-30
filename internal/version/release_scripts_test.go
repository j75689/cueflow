package version

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The release scripts run for real only on a release tag; these tests run them in a copy of the repository
// layout, from another working directory, with stubs for go, gh and cosign.

// writeFiles writes files (executable) under dir.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for path, body := range files {
		p := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// runScript runs a script of dir with dir/bin first on PATH, from a working directory outside dir.
func runScript(t *testing.T, dir string, env []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", args...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Env = append(cmd.Env, "TMPDIR="+t.TempDir())
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func readScript(t *testing.T, name string) string {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not found")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum not found")
	}
	b, err := os.ReadFile("../../scripts/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestBuildReleaseScript checks that scripts/build-release.sh refuses a tag other than Version and a missing
// dashboard before it builds anything, and otherwise builds the four binaries and their SHA256SUMS.
func TestBuildReleaseScript(t *testing.T) {
	script := readScript(t, "build-release.sh")
	versionGo, err := os.ReadFile("version.go")
	if err != nil {
		t.Fatal(err)
	}
	// go build ... -o <out> ./cmd/cueflow: writes the target into <out>.
	fakeGo := "#!/bin/sh\nwhile [ $# -gt 0 ]; do [ \"$1\" = -o ] && out=$2; shift; done\necho \"$GOOS/$GOARCH\" >\"$out\"\n"
	for name, tc := range map[string]struct {
		tag       string
		dashboard bool
		wantErr   string
	}{
		"no tag":            {"", true, ""},
		"matching tag":      {"v" + Version, true, ""},
		"other tag":         {"v0.0.1", true, "does not match version.Version " + Version},
		"prerelease tag":    {"v" + Version + "-rc.1", true, "does not match version.Version"},
		"no dashboard":      {"", false, "run make web first"},
		"tag, no dashboard": {"v" + Version, false, "run make web first"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{
				"scripts/build-release.sh":    script,
				"internal/version/version.go": string(versionGo),
				"bin/go":                      fakeGo,
			}
			if tc.dashboard {
				files["internal/webui/dist/index.html"] = "<html></html>"
			}
			writeFiles(t, dir, files)
			out, err := runScript(t, dir, []string{"RELEASE_TAG=" + tc.tag}, filepath.Join(dir, "scripts/build-release.sh"))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(out, tc.wantErr) {
					t.Fatalf("want failure with %q, got err=%v\n%s", tc.wantErr, err, out)
				}
				if _, err := os.Stat(filepath.Join(dir, "dist")); !os.IsNotExist(err) {
					t.Fatalf("dist exists after a refused build (stat: %v)\n%s", err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			var want strings.Builder
			for _, target := range []string{"darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64"} {
				fmt.Fprintf(&want, "%x  cueflow-%s\n", sha256.Sum256([]byte(target+"\n")), strings.Replace(target, "/", "-", 1))
			}
			got, err := os.ReadFile(filepath.Join(dir, "dist/SHA256SUMS"))
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if string(got) != want.String() {
				t.Fatalf("SHA256SUMS:\n%s\nwant:\n%s", got, want.String())
			}
		})
	}
}

// TestVerifyReleaseScript checks that scripts/verify-release.sh fails when an asset is missing or modified,
// the signature does not verify, or this machine's binary reports another version. The gh stub serves the
// release from a directory; the cosign stub accepts any bundle that exists, but only for this repository's
// release workflow at the tag.
func TestVerifyReleaseScript(t *testing.T) {
	script := readScript(t, "verify-release.sh")
	const tag = "v1.2.3"
	bin := "cueflow-" + runtime.GOOS + "-" + runtime.GOARCH
	// gh release download <tag> --repo <repo> --dir <dir>
	fakeGh := "#!/bin/sh\ncp \"$RELEASE\"/* \"$7\"/\n"
	// cosign verify-blob --bundle <bundle> --certificate-identity <id> ... <blob>
	fakeCosign := "#!/bin/sh\n[ -n \"$COSIGN_FAIL\" ] && exit 1\n" +
		"[ \"$5\" = https://github.com/j75689/cueflow/.github/workflows/release-binaries.yml@refs/tags/" + tag + " ] && [ -f \"$3\" ] && [ -f \"${10}\" ]\n"
	for name, tc := range map[string]struct {
		args    []string
		version string // what the binary for this machine prints
		edit    func(release string)
		env     string
		fail    bool
		wantErr string // in the output when it fails
	}{
		"ok":     {args: []string{tag}, version: "1.2.3"},
		"no tag": {fail: true, wantErr: "usage: scripts/verify-release.sh vX.Y.Z"},
		"modified binary": {args: []string{tag}, version: "1.2.3", fail: true, wantErr: bin + ": FAILED", edit: func(release string) {
			if err := os.WriteFile(filepath.Join(release, bin), []byte("#!/bin/sh\necho evil\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		"no SHA256SUMS": {args: []string{tag}, version: "1.2.3", fail: true, edit: func(release string) {
			if err := os.Remove(filepath.Join(release, "SHA256SUMS")); err != nil {
				t.Fatal(err)
			}
		}},
		"no bundle": {args: []string{tag}, version: "1.2.3", fail: true, edit: func(release string) {
			if err := os.Remove(filepath.Join(release, "SHA256SUMS.sigstore.json")); err != nil {
				t.Fatal(err)
			}
		}},
		"bad signature": {args: []string{tag}, version: "1.2.3", env: "COSIGN_FAIL=1", fail: true},
		"other version": {args: []string{tag}, version: "1.2.2", fail: true, wantErr: `reports "cueflow 1.2.2", want "cueflow 1.2.3"`},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			release := filepath.Join(dir, "release")
			binary := "#!/bin/sh\necho cueflow " + tc.version + "\n"
			writeFiles(t, dir, map[string]string{
				"scripts/verify-release.sh":        script,
				"bin/gh":                           fakeGh,
				"bin/cosign":                       fakeCosign,
				"release/" + bin:                   binary,
				"release/SHA256SUMS":               fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(binary)), bin),
				"release/SHA256SUMS.sigstore.json": "{}",
			})
			if tc.edit != nil {
				tc.edit(release)
			}
			env := []string{"RELEASE=" + release, "COSIGN_FAIL="}
			if tc.env != "" {
				env = append(env, tc.env)
			}
			out, err := runScript(t, dir, env, append([]string{filepath.Join(dir, "scripts/verify-release.sh")}, tc.args...)...)
			if !tc.fail {
				if err != nil || !strings.Contains(out, "ok: "+tag+" verified, "+bin+" reports cueflow 1.2.3") {
					t.Fatalf("want success, got err=%v\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(out, tc.wantErr) || strings.Contains(out, "ok: ") {
				t.Fatalf("want failure with %q, got err=%v\n%s", tc.wantErr, err, out)
			}
		})
	}
}
