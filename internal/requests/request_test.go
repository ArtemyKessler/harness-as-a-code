package requests

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
)

func completeRequest() *Request {
	return &Request{
		Title:        "allow pypi",
		Layer:        Team,
		Changes:      []ChangeSpec{{Path: "harness.yaml", Content: "version: 1\n"}},
		Why:          "pip install is blocked",
		Alternatives: []string{"vendored the wheel: too large"},
		Checklist: Checklist{
			Necessary: "no mirror available", Duration: "permanent",
			Permissions: "none", Network: "pypi.org GET", Secrets: "none", Context: "none",
			Risks: "supply chain", Verification: "pip install works in hac run",
		},
	}
}

func TestValidateComplete(t *testing.T) {
	if p := completeRequest().Validate(); len(p) != 0 {
		t.Fatalf("problems: %v", p)
	}
}

func TestValidateListsEveryMissingField(t *testing.T) {
	p := strings.Join((&Request{}).Validate(), "\n")
	for _, f := range []string{"title:", "layer:", "changes:", "why:", "alternatives:",
		"checklist.necessary:", "checklist.duration:", "checklist.permissions:", "checklist.network:",
		"checklist.secrets:", "checklist.context:", "checklist.risks:", "checklist.verification:"} {
		if !strings.Contains(p, f) {
			t.Errorf("missing problem for %q in:\n%s", f, p)
		}
	}
	r := completeRequest()
	r.Checklist.Duration = "forever"
	if p := strings.Join(r.Validate(), "\n"); !strings.Contains(p, "checklist.duration: must be temporary or permanent") {
		t.Errorf("duration: %s", p)
	}
	r = completeRequest()
	r.Alternatives = []string{"  "}
	if p := strings.Join(r.Validate(), "\n"); !strings.Contains(p, "alternatives[0]: required") {
		t.Errorf("blank alternative: %s", p)
	}
}

func TestAllowedPathTeam(t *testing.T) {
	ok := []string{"harness.yaml", "harness/rules/a.md", ".claude/settings.json", "sub/AGENTS.md", "CLAUDE.md", ".mcp.json"}
	bad := []string{"harness.lock", "harness.local.yaml", ".hac/render/x", ".git/hooks/pre-push", ".git/config",
		"sub/.git/config", "../x", "/etc/passwd", "a/../../x", "src/main.go", "", ".", "harness/./a", "harness//a",
		"harness/a\x1b", `harness\a`}
	for _, p := range ok {
		if err := AllowedPath(Team, p); err != nil {
			t.Errorf("%q: unexpected %v", p, err)
		}
	}
	for _, p := range bad {
		if err := AllowedPath(Team, p); err == nil {
			t.Errorf("%q: expected rejection", p)
		}
	}
}

func TestAllowedPathPersonal(t *testing.T) {
	if err := AllowedPath(Personal, "harness.local.yaml"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"harness.yaml", "harness/a.md", "sub/harness.local.yaml", ".claude/x"} {
		if AllowedPath(Personal, p) == nil {
			t.Errorf("%q: expected rejection", p)
		}
	}
}

func TestValidateLimits(t *testing.T) {
	r := completeRequest()
	r.Changes = nil
	for i := 0; i < 21; i++ {
		r.Changes = append(r.Changes, ChangeSpec{Path: "harness/f" + strings.Repeat("x", i) + ".md", Content: "x"})
	}
	if p := strings.Join(r.Validate(), "\n"); !strings.Contains(p, "changes: at most 20 files") {
		t.Errorf("count: %s", p)
	}
	r = completeRequest()
	r.Changes[0].Content = strings.Repeat("a", 129*1024)
	if p := strings.Join(r.Validate(), "\n"); !strings.Contains(p, "changes[0].content: larger than 128 KiB") {
		t.Errorf("size: %s", p)
	}
	r = completeRequest()
	r.Changes = append(r.Changes, ChangeSpec{Path: "harness.yaml", Content: "y"})
	if p := strings.Join(r.Validate(), "\n"); !strings.Contains(p, "changes[1].path: duplicate") {
		t.Errorf("dup: %s", p)
	}
	r = completeRequest()
	r.Why = strings.Repeat("w", 257*1024)
	if p := strings.Join(r.Validate(), "\n"); !strings.Contains(p, "request: larger than 256 KiB") {
		t.Errorf("total: %s", p)
	}
	r = completeRequest()
	r.Changes[0] = ChangeSpec{Path: "harness.yaml", Content: "x", Delete: true}
	if p := strings.Join(r.Validate(), "\n"); !strings.Contains(p, "changes[0]: delete must not carry content") {
		t.Errorf("delete: %s", p)
	}
	r = completeRequest()
	r.Layer = Personal
	if p := strings.Join(r.Validate(), "\n"); !strings.Contains(p, "changes[0].path:") {
		t.Errorf("layer paths: %s", p)
	}
}

func TestSanitize(t *testing.T) {
	if got := Sanitize("a\x1b[31mb\r\n"); got != `a\u001b[31mb\u000d`+"\n" {
		t.Fatalf("got %q", got)
	}
	if got := Sanitize("x\u202ey\x7f\tz\xff"); got != `x\u202ey\u007f`+"\tz"+`\ufffd` {
		t.Fatalf("got %q", got)
	}
}

func TestNewIDFormat(t *testing.T) {
	id, err := NewID(time.Date(2026, 12, 6, 1, 0, 0, 0, time.FixedZone("x", 3*3600)), bytes.NewReader([]byte{0xde, 0xad, 0xbe, 0xef}))
	if err != nil {
		t.Fatal(err)
	}
	if id != "20261205-deadbeef" {
		t.Fatalf("got %s", id)
	}
	if !regexp.MustCompile(`^\d{8}-[0-9a-f]{8}$`).MatchString(id) || !ValidID(id) || ValidID("../x") {
		t.Fatal("ValidID")
	}
}

// Final review I4: invisible format characters (Unicode Cf) are escaped too.
func TestSanitizeFormatChars(t *testing.T) {
	in := "a\U000E0041b\u2060c\u00add\u180ee\ufff9f\u0600g"
	want := `a\udb40\udc41b\u2060c\u00add\u180ee\ufff9f\u0600g`
	if got := Sanitize(in); got != want {
		t.Fatalf("got %q", got)
	}
	var back string
	if err := json.Unmarshal([]byte(`"`+want+`"`), &back); err != nil || back != in {
		t.Fatalf("escapes must stay valid JSON: %v %q", err, back)
	}
}
