package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const oauthMCP = "  linear: { url: \"https://mcp.linear.app/mcp\", auth: oauth, network: [] }\n"

func TestMCPLoginArgs(t *testing.T) {
	for agent, want := range map[string]string{
		"claude-code": "--user agent agent /usr/local/lib/hac/real/claude mcp login linear --no-browser",
		"codex":       "--user agent agent /usr/local/lib/hac/real/codex mcp login linear --no-browser",
	} {
		s := newSbx(t, map[string]string{"harness.yaml": sandboxYAML + oauthMCP})
		s.dock.ps = runningPS
		code, out, e := s.run("mcp", "login", agent, "linear")
		if code != 0 {
			t.Fatalf("%s: %d %s %s", agent, code, out, e)
		}
		if !s.dock.called(want) || !s.dock.called("hac auth repair "+agent) {
			t.Fatalf("%s calls %v", agent, s.dock.calls)
		}
		evs := hostEvents(t, s.dir)
		last := evs[len(evs)-1].Attributes
		if last["hac.event"] != "mcp.login" || last["hac.agent"] != agent || last["hac.mcp"] != "linear" || last["hac.ok"] != true {
			t.Fatalf("event %v", last)
		}
	}
}

func TestMCPLoginRejects(t *testing.T) {
	s := newSbx(t, map[string]string{"harness.yaml": sandboxYAML + oauthMCP})
	s.dock.ps = runningPS
	if code, _, e := s.run("mcp", "login", "claude-code", "github"); code == 0 || !strings.Contains(e, "github is not a remote OAuth MCP server (auth: oauth)") {
		t.Fatalf("%d %s", code, e)
	}
	if code, _, _ := s.run("mcp", "login", "gemini", "linear"); code == 0 {
		t.Fatal("unknown agent accepted")
	}
	s.dock.ps = ""
	if code, _, e := s.run("mcp", "login", "claude-code", "linear"); code == 0 || !strings.Contains(e, "run hac up first") {
		t.Fatalf("%d %s", code, e)
	}
}

func TestAuthStatusListsOAuth(t *testing.T) {
	s := newSbx(t, map[string]string{"harness.yaml": sandboxYAML + oauthMCP})
	code, out, e := s.run("auth", "status")
	if code != 0 || !strings.Contains(out, "remote MCP linear (oauth): sign in with hac mcp login <agent> linear") {
		t.Fatalf("%d %s %s", code, out, e)
	}
}

func proxyLogsRepo(t *testing.T, harness string) string {
	t.Helper()
	dir := t.TempDir()
	logs := filepath.Join(dir, ".hac", "logs", "proxy")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(filepath.Join("testdata", "proxylogs"))
	for _, e := range ents {
		b, _ := os.ReadFile(filepath.Join("testdata", "proxylogs", e.Name()))
		_ = os.WriteFile(filepath.Join(logs, e.Name()), b, 0o644)
	}
	_ = os.WriteFile(filepath.Join(dir, "harness.yaml"), []byte(harness), 0o644)
	return dir
}

const suggestYAML = `version: 1
# team harness
network: { egress: [api.anthropic.com] }
mcp:
  gh: { package: "npm:@modelcontextprotocol/server-github@*", network: [] } # GitHub
`

func TestSuggestEgress(t *testing.T) {
	dir := proxyLogsRepo(t, suggestYAML)
	lines, malformed, err := readJournal(dir, time.Time{})
	if err != nil || malformed != 1 {
		t.Fatalf("malformed %d err %v", malformed, err)
	}
	r, _, _, err := resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, notes := suggestEgress(lines, r)
	want := []Suggestion{
		{Target: "mcp.gh.network", Host: "api.github.com", Known: "npm:@modelcontextprotocol/server-github", File: "harness.yaml"},
		{Target: "mcp.gh.network", Host: "db.test:5432", File: "harness.yaml"},
		{Target: "network.egress", Host: "pypi.example.org", File: "harness.yaml"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "mcp-gone") {
		t.Fatalf("notes %v", notes)
	}
}

func TestApplySuggestions(t *testing.T) {
	doc := []byte(suggestYAML + "  other: { image: \"x@sha256:1\" }\n")
	s := []Suggestion{{Target: "mcp.gh.network", Host: "api.github.com"}, {Target: "mcp.other.network", Host: "o.test"}, {Target: "network.egress", Host: "pypi.example.org"}}
	out, err := applySuggestions(doc, s)
	if err != nil {
		t.Fatal(err)
	}
	str := string(out)
	for _, w := range []string{"# team harness", "# GitHub", "api.github.com", "o.test", "pypi.example.org", "api.anthropic.com"} {
		if !strings.Contains(str, w) {
			t.Errorf("missing %q in\n%s", w, str)
		}
	}
	again, err := applySuggestions(out, s)
	if err != nil || string(again) != str {
		t.Fatalf("not idempotent:\n%s\n---\n%s", str, again)
	}
}

func TestEgressSuggestCommand(t *testing.T) {
	dir := proxyLogsRepo(t, suggestYAML)
	code, out, e := run("-C", dir, "egress", "suggest")
	if code != 0 || !strings.Contains(out, "mcp.gh.network: api.github.com (catalog: npm:@modelcontextprotocol/server-github)") ||
		!strings.Contains(out, "network.egress: pypi.example.org (widens the agent's egress)") ||
		!strings.Contains(out, "review the change, then commit it; hac never opens egress by itself") {
		t.Fatalf("%d\n%s\n%s", code, out, e)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "harness.yaml"))
	if string(before) != suggestYAML {
		t.Fatal("suggest without --write changed harness.yaml")
	}
	if code, _, e := run("-C", dir, "egress", "suggest", "--write"); code != 0 {
		t.Fatal(e)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "harness.yaml"))
	if !strings.Contains(string(after), "api.github.com") {
		t.Fatalf("not written:\n%s", after)
	}
}
