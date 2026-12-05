// Package requests models harness change requests filed by an agent (spec §9.1).
// Everything in a request is untrusted agent text.
package requests

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// Layer is the harness layer a request changes.
type Layer string

const (
	Team     Layer = "team"
	Personal Layer = "personal"
)

// Limits (plan 4, Global Constraints).
const (
	MaxRequestBytes = 256 << 10
	MaxFiles        = 20
	MaxFileBytes    = 128 << 10
)

// LocalFile is the only path a personal-layer request may change.
const LocalFile = "harness.local.yaml"

// ChangeSpec is one proposed file: Content is the whole new file; Delete removes it.
type ChangeSpec struct {
	Path    string `json:"path"`
	Content string `json:"content,omitempty"`
	Delete  bool   `json:"delete,omitempty"`
}

// Checklist is the mandatory self-assessment of a request.
type Checklist struct {
	Necessary    string `json:"necessary"`
	Duration     string `json:"duration"`
	Permissions  string `json:"permissions"`
	Network      string `json:"network"`
	Secrets      string `json:"secrets"`
	Context      string `json:"context"`
	Risks        string `json:"risks"`
	Verification string `json:"verification"`
}

// Decision records a human's verdict.
type Decision struct {
	At     time.Time `json:"at"`
	By     string    `json:"by,omitempty"`
	Reason string    `json:"reason,omitempty"`
	Branch string    `json:"branch,omitempty"`
}

// Request is a harness change request. Agent and Session come from the agent's
// tool arguments and are display-only.
type Request struct {
	ID           string       `json:"id"`
	Title        string       `json:"title"`
	Layer        Layer        `json:"layer"`
	Changes      []ChangeSpec `json:"changes"`
	Why          string       `json:"why"`
	Alternatives []string     `json:"alternatives"`
	Checklist    Checklist    `json:"checklist"`
	Agent        string       `json:"agent,omitempty"`
	Session      string       `json:"session,omitempty"`
	Status       string       `json:"status"`
	Decision     *Decision    `json:"decision,omitempty"`
	FiledAt      time.Time    `json:"filed_at"`
}

const (
	StatusPending  = "pending"
	StatusApplied  = "applied"
	StatusRejected = "rejected"
)

func blank(s string) bool { return strings.TrimSpace(s) == "" }

// Validate lists every problem, each prefixed with the field name; empty means valid.
func (r *Request) Validate() []string {
	var p []string
	add := func(f string, a ...any) { p = append(p, fmt.Sprintf(f, a...)) }
	if blank(r.Title) {
		add("title: required")
	}
	if r.Layer != Team && r.Layer != Personal {
		add("layer: must be team or personal")
	}
	if len(r.Changes) == 0 {
		add("changes: at least one file")
	}
	if len(r.Changes) > MaxFiles {
		add("changes: at most %d files", MaxFiles)
	}
	seen := map[string]bool{}
	for i, c := range r.Changes {
		if r.Layer == Team || r.Layer == Personal {
			if err := AllowedPath(r.Layer, c.Path); err != nil {
				add("changes[%d].path: %v", i, err)
			}
		}
		if seen[c.Path] {
			add("changes[%d].path: duplicate", i)
		}
		seen[c.Path] = true
		if len(c.Content) > MaxFileBytes {
			add("changes[%d].content: larger than 128 KiB", i)
		}
		if c.Delete && c.Content != "" {
			add("changes[%d]: delete must not carry content", i)
		}
		if !utf8.ValidString(c.Content) {
			add("changes[%d].content: not valid UTF-8", i)
		}
	}
	if blank(r.Why) {
		add("why: required")
	}
	if len(r.Alternatives) == 0 {
		add("alternatives: at least one (what you tried without changing the harness)")
	}
	for i, a := range r.Alternatives {
		if blank(a) {
			add("alternatives[%d]: required", i)
		}
	}
	c := r.Checklist
	for _, f := range []struct{ name, v string }{
		{"necessary", c.Necessary}, {"duration", c.Duration}, {"permissions", c.Permissions},
		{"network", c.Network}, {"secrets", c.Secrets}, {"context", c.Context},
		{"risks", c.Risks}, {"verification", c.Verification},
	} {
		if blank(f.v) {
			add("checklist.%s: required (write none if there is no impact)", f.name)
		}
	}
	if !blank(c.Duration) && c.Duration != "temporary" && c.Duration != "permanent" {
		add("checklist.duration: must be temporary or permanent")
	}
	if b, err := json.Marshal(r); err == nil && len(b) > MaxRequestBytes {
		add("request: larger than 256 KiB")
	}
	return p
}

// AllowedPath checks that p is a clean repository path the layer may change.
func AllowedPath(l Layer, p string) error {
	if p == "" || p == "." {
		return errors.New("empty path")
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || r == '\\' || !utf8.ValidRune(r) {
			return errors.New("path contains a control character or backslash")
		}
	}
	if !utf8.ValidString(p) {
		return errors.New("path is not valid UTF-8")
	}
	if path.IsAbs(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
		return errors.New("path must be relative and clean, inside the repository")
	}
	if l == Personal {
		if p != LocalFile {
			return errors.New("a personal request may change only harness.local.yaml")
		}
		return nil
	}
	if p == LocalFile {
		return errors.New("harness.local.yaml belongs to the personal layer")
	}
	if p == "harness.lock" {
		return errors.New("harness.lock is regenerated by hac lock, not edited")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".git" || seg == ".hac" {
			return fmt.Errorf("%s is not part of the harness", seg)
		}
	}
	if p == "harness.yaml" || strings.HasPrefix(p, "harness/") {
		return nil
	}
	for _, g := range render.ProtectedPaths {
		if ok, _ := doublestar.Match(g, p); ok {
			return nil
		}
	}
	return errors.New("not a harness path (harness.yaml, harness/, agent configs and instructions)")
}

// Sanitize escapes control characters (except \n and \t), format characters
// (bidi controls, zero-width, tags) and invalid UTF-8 so agent text cannot drive the host terminal.
func Sanitize(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		switch {
		case r == utf8.RuneError && n == 1:
			b.WriteString(`\ufffd`)
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r > 0xffff && unicode.Is(unicode.Cf, r):
			// a surrogate pair keeps the escape valid inside JSON (hac requests/logs --json)
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.Is(unicode.Cf, r):
			// Cf covers bidi controls, zero-width and tag characters: invisible text the
			// model would still read (final review I4)
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

var idRE = regexp.MustCompile(`^\d{8}-[0-9a-f]{8}$`)

// ValidID reports whether id has the form <yyyymmdd>-<8 hex>.
func ValidID(id string) bool { return idRE.MatchString(id) }

// NewID returns <yyyymmdd UTC>-<8 hex from rand>.
func NewID(now time.Time, rand io.Reader) (string, error) {
	var b [4]byte
	if _, err := io.ReadFull(rand, b[:]); err != nil {
		return "", err
	}
	return now.UTC().Format("20060102") + "-" + hex.EncodeToString(b[:]), nil
}
