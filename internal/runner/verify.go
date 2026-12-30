package runner

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

// releaseBase is where cueflow's releases are downloaded from. The server never names a URL or a hash, only a
// version; tests point this at a fake release server.
var releaseBase = "https://github.com/j75689/cueflow/releases/download"

// A release's SHA256SUMS is signed (cosign keyless) by this workflow on the release's tag, pushed.
const (
	releaseWorkflow = "https://github.com/j75689/cueflow/.github/workflows/release-binaries.yml@refs/tags/v"
	releaseIssuer   = "https://token.actions.githubusercontent.com"
	releaseTrigger  = "push"
)

// maxBinary bounds a downloaded binary; cueflow's are well under it.
const maxBinary = 512 << 20

// assetName is this platform's binary in a release.
func assetName() string { return "cueflow-" + runtime.GOOS + "-" + runtime.GOARCH }

// releaseIdentity is the signing certificate release v's SHA256SUMS must carry: the release workflow on tag v,
// run by a push, as GitHub Actions' OIDC issuer vouches.
func releaseIdentity(v string) (verify.CertificateIdentity, error) {
	san, err := verify.NewSANMatcher(releaseWorkflow+v, "")
	if err != nil {
		return verify.CertificateIdentity{}, err
	}
	issuer, err := verify.NewIssuerMatcher(releaseIssuer, "")
	if err != nil {
		return verify.CertificateIdentity{}, err
	}
	return verify.NewCertificateIdentity(san, issuer, certificate.Extensions{GithubWorkflowTrigger: releaseTrigger})
}

// newVerifier wants a signature recorded in a transparency log, at a time that the log or a timestamp authority
// vouches for. Either will do: Rekor v2 entries carry no time of their own, and a runner that insisted on one
// could never update again once Sigstore signs with v2.
func newVerifier(tm root.TrustedMaterial) (*verify.Verifier, error) {
	return verify.NewVerifier(tm, verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
}

// verifySums checks that entity signs sums with a certificate of identity (see newVerifier), against the trusted
// material tm.
func verifySums(tm root.TrustedMaterial, entity verify.SignedEntity, sums []byte, identity verify.CertificateIdentity) error {
	v, err := newVerifier(tm)
	if err != nil {
		return err
	}
	_, err = v.Verify(entity, verify.NewPolicy(verify.WithArtifact(bytes.NewReader(sums)), verify.WithCertificateIdentity(identity)))
	return err
}

// trustedRoot is Sigstore's public-good trust root, fetched through its TUF repository starting from the root
// sigstore-go embeds, and cached in dir. No snapshot is kept in the binary: it would go stale when Sigstore
// rotates its keys.
func trustedRoot(dir string) (root.TrustedMaterial, error) {
	return root.FetchTrustedRootWithOptions(tuf.DefaultOptions().WithCachePath(dir))
}

// verifyRelease checks that bundleJSON is release v's signature over sums, with the trust root cached in dir;
// tests replace it.
var verifyRelease = func(dir string, bundleJSON, sums []byte, v string) error {
	var b bundle.Bundle
	if err := b.UnmarshalJSON(bundleJSON); err != nil {
		return fmt.Errorf("read the signature bundle: %w", err)
	}
	tm, err := trustedRoot(dir)
	if err != nil {
		return fmt.Errorf("get Sigstore's trust root: %w", err)
	}
	identity, err := releaseIdentity(v)
	if err != nil {
		return err
	}
	return verifySums(tm, &b, sums, identity)
}

// sumFor is name's sha256 in a SHA256SUMS file ("<hex>  <name>" lines).
func sumFor(sums []byte, name string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			if b, err := hex.DecodeString(f[0]); err != nil || len(b) != sha256.Size {
				return "", fmt.Errorf("SHA256SUMS: %s: not a sha256", name)
			}
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS lists no %s", name)
}

// downloadRelease downloads release v's binary for this platform to dst (mode 0755) after checking the signature
// over the release's SHA256SUMS, then that the binary's sha256 is its line there. sigstoreDir caches the trust
// root. It returns that sha256; dst is removed on any failure.
func downloadRelease(ctx context.Context, v, dst, sigstoreDir string) (sum string, err error) {
	base := releaseBase + "/v" + v + "/"
	sums, err := fetch(ctx, base+"SHA256SUMS", 1<<20)
	if err != nil {
		return "", err
	}
	sig, err := fetch(ctx, base+"SHA256SUMS.sigstore.json", 1<<20)
	if err != nil {
		return "", err
	}
	if err := verifyRelease(sigstoreDir, sig, sums, v); err != nil {
		return "", fmt.Errorf("verify the signature of v%s's SHA256SUMS: %w", v, err)
	}
	want, err := sumFor(sums, assetName())
	if err != nil {
		return "", err
	}
	body, err := get(ctx, base+assetName())
	if err != nil {
		return "", err
	}
	defer body.Close()
	// A new file, not one (or a symlink) left there by someone else.
	_ = os.Remove(dst)
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return "", err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(dst)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, maxBinary+1))
	if err != nil {
		return "", fmt.Errorf("download %s: %w", assetName(), err)
	}
	if n > maxBinary {
		return "", fmt.Errorf("download %s: larger than %d bytes", assetName(), maxBinary)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return "", fmt.Errorf("%s: sha256 %s, but SHA256SUMS says %s", assetName(), got, want)
	}
	return want, nil
}

// checkSum checks that the file at path has sha256 want.
func checkSum(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%s changed since it was verified: sha256 %s, want %s", filepath.Base(path), got, want)
	}
	return nil
}

// get fetches url from the release host. It is a plain client: the runner's headers are for CueFlow and must
// never reach another host.
func get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	return resp.Body, nil
}

// fetch reads url, at most limit bytes.
func fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	body, err := get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	if int64(len(data)) > limit {
		return nil, errors.New("GET " + url + ": too large")
	}
	return data, nil
}
