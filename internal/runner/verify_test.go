package runner

import (
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/testing/ca"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

// The identity a release's SHA256SUMS must be signed with: exactly the release workflow on the release's tag,
// GitHub Actions' issuer, run by a push.
func TestReleaseIdentity(t *testing.T) {
	id, err := releaseIdentity("1.12.0")
	if err != nil {
		t.Fatal(err)
	}
	if id.SubjectAlternativeName.SubjectAlternativeName != "https://github.com/j75689/cueflow/.github/workflows/release-binaries.yml@refs/tags/v1.12.0" ||
		id.SubjectAlternativeName.Regexp.String() != "" {
		t.Errorf("SAN %+v", id.SubjectAlternativeName)
	}
	if id.Issuer.Issuer != "https://token.actions.githubusercontent.com" || id.Issuer.Regexp.String() != "" {
		t.Errorf("issuer %+v", id.Issuer)
	}
	if id.Extensions.GithubWorkflowTrigger != "push" {
		t.Errorf("trigger %q", id.Extensions.GithubWorkflowTrigger)
	}
}

// verifySums with real signatures, from a test Sigstore (its CA, transparency log and timestamp authority).
func TestVerifySums(t *testing.T) {
	vs, err := ca.NewVirtualSigstore()
	if err != nil {
		t.Fatal(err)
	}
	sums := []byte(strings.Repeat("ab", 32) + "  cueflow-linux-amd64\n")
	san := releaseWorkflow + "1.12.0"
	signed, err := vs.Sign(san, releaseIssuer, sums)
	if err != nil {
		t.Fatal(err)
	}
	// The test CA cannot put GitHub's extensions in a certificate, so the full identity is checked by its
	// refusing this one, and the rest with the same identity without the trigger.
	noTrigger := func(v string) verify.CertificateIdentity {
		id, err := verify.NewShortCertificateIdentity(releaseIssuer, "", releaseWorkflow+v, "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if err := verifySums(vs, signed, sums, noTrigger("1.12.0")); err != nil {
		t.Fatalf("a good signature was refused: %v", err)
	}
	full, _ := releaseIdentity("1.12.0")
	if err := verifySums(vs, signed, sums, full); err == nil || !strings.Contains(err.Error(), "push") {
		t.Errorf("a certificate without the push trigger was accepted: %v", err)
	}
	if err := verifySums(vs, signed, append([]byte("00  cueflow-evil\n"), sums...), noTrigger("1.12.0")); err == nil {
		t.Error("changed SHA256SUMS were accepted")
	}
	if err := verifySums(vs, signed, sums, noTrigger("1.12.1")); err == nil {
		t.Error("another tag's signature was accepted")
	}
	other, err := vs.Sign("https://github.com/someone/cueflow/.github/workflows/release-binaries.yml@refs/tags/v1.12.0", releaseIssuer, sums)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifySums(vs, other, sums, noTrigger("1.12.0")); err == nil {
		t.Error("a fork's signature was accepted")
	}
	wrongIssuer, err := vs.Sign(san, "https://accounts.google.com", sums)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifySums(vs, wrongIssuer, sums, noTrigger("1.12.0")); err == nil {
		t.Error("another issuer's signature was accepted")
	}
	stranger, err := ca.NewVirtualSigstore()
	if err != nil {
		t.Fatal(err)
	}
	if err := verifySums(stranger, signed, sums, noTrigger("1.12.0")); err == nil {
		t.Error("a signature from another trust root was accepted")
	}
}

// A Rekor v2 entry carries no time of its own; the timestamp authority's is enough.
func TestVerifyAcceptsRekorV2(t *testing.T) {
	vs, err := ca.NewVirtualSigstore()
	if err != nil {
		t.Fatal(err)
	}
	// The test Sigstore makes v2 entries only for attestations, so this checks verifySums' options, not the sums.
	signed, err := vs.AttestHashedRekordV2(releaseWorkflow+"1.12.0", releaseIssuer,
		[]byte(`{"_type":"https://in-toto.io/Statement/v0.1","predicateType":"test","subject":[{"name":"SHA256SUMS","digest":{"sha256":"`+strings.Repeat("ab", 32)+`"}}],"predicate":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	id, err := verify.NewShortCertificateIdentity(releaseIssuer, "", releaseWorkflow+"1.12.0", "")
	if err != nil {
		t.Fatal(err)
	}
	v, err := newVerifier(vs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(signed, verify.NewPolicy(verify.WithoutArtifactUnsafe(), verify.WithCertificateIdentity(id))); err != nil {
		t.Errorf("a Rekor v2 entry with a signed timestamp was refused: %v", err)
	}
}
