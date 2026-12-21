package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/j75689/cueflow/internal/connector"
)

// Slugify derives an ASCII slug; non-ASCII names (e.g. Chinese) fall back to "agent-xxxx".
func Slugify(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteRune('-')
			dash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		s = "agent-" + uuid.NewString()[:4]
	}
	if len(s) > 63 {
		s = s[:63]
	}
	return s
}

// JobFinished reports whether a runner job is over.
func JobFinished(status string) bool {
	return status != JobQueued && status != JobRunning && status != JobCanceling
}

// NewToken returns a random token with prefix and its SHA-256 (the only thing stored).
func NewToken(prefix string) (plain string, hash []byte) {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	plain = prefix + hex.EncodeToString(b)
	return plain, HashToken(plain)
}

func HashToken(plain string) []byte {
	h := sha256.Sum256([]byte(plain))
	return h[:]
}

func runnerLabels(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, l := range in {
		l = strings.ToLower(strings.TrimSpace(l))
		if l != "" && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out
}

// CleanLabels normalizes runner labels the way the store keeps them.
func CleanLabels(in []string) []string { return runnerLabels(in) }

// Invalid is a ValidationError for a caller error.
func Invalid(msg string) error { return &ValidationError{Msg: msg} }

// InvalidBecause is Invalid(msg) that also matches cause (a domain error such as
// domain.ErrConflict) with errors.Is; its message is msg alone.
func InvalidBecause(cause error, msg string) error {
	return &causedError{err: &ValidationError{Msg: msg}, cause: cause}
}

type causedError struct {
	err   *ValidationError
	cause error
}

func (e *causedError) Error() string   { return e.err.Error() }
func (e *causedError) Unwrap() []error { return []error{e.err, e.cause} }

// ToolPrefixConflict refuses a tool server name whose tool prefix (connector.ToolPrefix) another
// tool server in tools, other than self, already has: agents may be granted both, and the second
// server's tools would be renamed out from under the prefix the prompt names. Connectors are
// instance-wide, so tools is every tool server.
func ToolPrefixConflict(name string, self uuid.UUID, tools []*Connector) error {
	prefix := connector.ToolPrefix(name)
	for _, c := range tools {
		if c.ID != self && connector.ToolPrefix(c.Name) == prefix {
			return Invalid(fmt.Sprintf("tool server %q already gives its tools the name prefix %q (from the first 20 characters of its name); choose a name that does not reduce to %q",
				c.Name, prefix+"__", prefix))
		}
	}
	return nil
}

// UniqueToolServerName returns name, the default name of a tool server created without one, or, if
// another tool server in tools has its tool prefix, the first of "MCP 2 · …", "MCP 3 · …", … whose
// prefix is free. The number follows the default's short first part, so it falls inside the prefix.
// Each candidate is checked as fit stores it, since cutting a name can change its prefix.
func UniqueToolServerName(name string, tools []*Connector, fit func(string) string) string {
	taken := map[string]bool{}
	for _, c := range tools {
		taken[connector.ToolPrefix(c.Name)] = true
	}
	base, detail, _ := strings.Cut(name, " · ")
	name = fit(name)
	for n := 2; taken[connector.ToolPrefix(name)]; n++ {
		name = fit(connector.WithDetail(fmt.Sprintf("%s %d", base, n), detail))
	}
	return name
}

// ValidTaskFileName checks a file name: valid UTF-8, 1–200 characters, "/"-separated parts that are
// neither empty nor "." or "..", no backslashes or control characters.
func ValidTaskFileName(name string) error {
	if !utf8.ValidString(name) {
		return Invalid("a file name must be valid UTF-8")
	}
	if n := utf8.RuneCountInString(name); n == 0 || n > maxTaskFileName {
		return Invalid(fmt.Sprintf("a file name must be 1 to %d characters", maxTaskFileName))
	}
	for _, r := range name {
		if r == '\\' || unicode.IsControl(r) {
			return Invalid("a file name can't contain backslashes or control characters")
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return Invalid(`a file name can't start or end with "/", or contain "//", "." or ".." parts`)
		}
	}
	return nil
}

// ValidPriority reports whether p is one of TaskPriorities.
func ValidPriority(p string) bool {
	for _, v := range TaskPriorities {
		if v == p {
			return true
		}
	}
	return false
}

// SameID reports whether two optional ids are both unset or equal.
func SameID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
