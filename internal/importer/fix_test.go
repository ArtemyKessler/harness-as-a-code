package importer

import (
	"strings"
	"testing"
	"testing/fstest"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func leaks(t *testing.T, ts Translated, lits ...string) {
	t.Helper()
	b, _ := yaml.Marshal(ts)
	all := string(b) + strings.Join(ts.Caveats, " ") + ts.Skipped
	for _, l := range lits {
		if strings.Contains(all, l) {
			t.Errorf("%s leaks %q: %s", ts.Name, l, all)
		}
	}
}

// Final review 1: credentials the token heuristics missed.
func TestTranslateConnectionStrings(t *testing.T) {
	a := Translate(stdio("npx", "-y", "@modelcontextprotocol/server-postgres@1", "postgresql://admin:Hunter2pw@db.internal:5432/app"))
	leaks(t, a, "Hunter2pw")
	if len(a.MCP.Args) != 0 || len(a.Caveats) == 0 {
		t.Errorf("arg: %+v", a)
	}
	s := stdio("npx", "-y", "pkg@1.0.0")
	s.Env = map[string]string{"DATABASE_URL": "postgres://u:Sup3rS3cretPw@h/db", "DB_PASS": "hunter2xyz", "DB_PWD": "x1", "MY_AUTH": "y1", "CREDENTIALS": "z1"}
	e := Translate(s)
	leaks(t, e, "Sup3rS3cretPw", "hunter2xyz")
	if len(e.MCP.Env) != 0 || len(e.Secrets) != 5 {
		t.Errorf("env: %+v %+v", e.MCP.Env, e.Secrets)
	}
	for _, u := range []string{"https://actions.zapier.com/mcp/sk-ak-abcdefghijklmnopqrstuvwx/sse", "https://server.smithery.ai/x/mcp?api_key=QQQQQQQQ1234", "https://h.example/mcp?token=abc"} {
		r := Translate(remote(u, nil))
		leaks(t, r, "sk-ak-abcdefghijklmnopqrstuvwx", "QQQQQQQQ1234", "token=abc")
		if r.Skipped == "" {
			t.Errorf("%s: not skipped: %+v", u, r.MCP)
		}
	}
	h := Translate(remote("https://h.example/mcp", map[string]string{"apikey": "shortsecret1", "X-Org": "acme"}))
	leaks(t, h, "shortsecret1")
	if h.MCP.Headers["X-Org"] != "acme" || !strings.HasPrefix(h.MCP.Headers["apikey"], "${") {
		t.Errorf("headers: %+v", h.MCP.Headers)
	}
	bad := Translate(remote("https://u:p#w%zz@h.example/mcp", nil))
	leaks(t, bad, "p#w%zz")
}

// Final review 3, 4: runner flags that take a value, @latest.
func TestTranslateRunnerFlags(t *testing.T) {
	for _, c := range []struct {
		s   Server
		pkg string
	}{
		{stdio("uvx", "-p", "3.12", "mcp-server-fetch"), "pypi:mcp-server-fetch"},
		{stdio("uvx", "--python", "3.12", "mcp-server-git"), "pypi:mcp-server-git"},
		{stdio("uvx", "--with", "requests", "mcp-server-time"), "pypi:mcp-server-time"},
		{stdio("npx", "--registry", "https://r.example", "-y", "pkg"), "npm:pkg"},
		{stdio("npx", "-y", "@upstash/context7-mcp@latest"), "npm:@upstash/context7-mcp"},
		{stdio("uvx", "mcp-server-fetch@latest"), "pypi:mcp-server-fetch"},
	} {
		ts := Translate(c.s)
		if ts.Skipped != "" || ts.MCP.Package != c.pkg || !ts.WantVersion {
			t.Errorf("%v: %+v", c.s.Args, ts)
		}
	}
}

// Final review 5: one literal secret name for two servers with different values.
func TestBuildSharedLiteralSecretNoted(t *testing.T) {
	a, b := stdio("npx", "a@1.0.0"), stdio("npx", "b@1.0.0")
	a.Env, b.Env = map[string]string{"API_KEY": "one-value"}, map[string]string{"API_KEY": "other-value"}
	m := Merge([]Translated{tr("a", ".mcp.json", Team, a), tr("b", ".mcp.json", Team, b)}, Defaults{})
	d, err := Build(Inputs{Servers: m.Servers, Settings: SettingsDraft{Agents: map[string]spec.Agent{}}})
	if err != nil {
		t.Fatal(err)
	}
	if !hasNote(d.Notes, "API_KEY") {
		t.Fatalf("notes: %+v", d.Notes)
	}
}

// Final review 6: secrets in permissions and hook commands.
func TestSettingsSecretLiterals(t *testing.T) {
	src := Sources{Team: Settings{Allow: []string{"Bash(curl -H 'Authorization: Bearer " + ghp + "')", "Bash(npm test)"},
		Deny:  []string{"Bash(echo " + ghp + ")"},
		Hooks: []HookCmd{{Event: "PreToolUse", Matcher: "Bash", Command: "check --token " + ghp, Origin: Origin{File: ".claude/settings.json"}}}}}
	d := ConvertSettings(src, nil, fstest.MapFS{}, AgentVersions{})
	all := strings.Join(d.Team.Allow, " ") + strings.Join(d.Team.Deny, " ")
	for _, h := range d.Hooks {
		all += string(h.Body)
	}
	for _, n := range d.Notes {
		all += n.Text
	}
	if strings.Contains(all, ghp) || len(d.Hooks) != 0 || len(d.Team.Allow) != 1 || len(d.Team.Deny) != 0 {
		t.Fatalf("settings: %+v", d)
	}
}
