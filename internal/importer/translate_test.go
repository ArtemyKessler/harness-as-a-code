package importer

import (
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

const ghp = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"

func stdio(cmd string, args ...string) Server {
	return Server{Name: "x", Origin: Origin{File: ".mcp.json", Key: "x"}, Type: "stdio", Command: cmd, Args: args}
}

func remote(u string, h map[string]string) Server {
	return Server{Name: "x", Origin: Origin{File: ".mcp.json", Key: "x"}, Type: "http", URL: u, Headers: h}
}

func secretNamed(ts Translated, name string) (SecretRef, bool) {
	for _, s := range ts.Secrets {
		if s.Name == name {
			return s, true
		}
	}
	return SecretRef{}, false
}

func TestTranslatePackages(t *testing.T) {
	for name, c := range map[string]struct {
		s        Server
		pkg, bin string
		args     []string
		want     bool
		mergeKey string
	}{
		"npx -y":         {stdio("npx", "-y", "@modelcontextprotocol/server-github"), "npm:@modelcontextprotocol/server-github", "", nil, true, "npm:@modelcontextprotocol/server-github"},
		"npx --yes ver":  {stdio("npx", "--yes", "pkg@1.2.3", "--flag", "x"), "npm:pkg@1.2.3", "", []string{"--flag", "x"}, false, "npm:pkg"},
		"npx -p":         {stdio("npx", "-p", "pkg", "tool", "a"), "npm:pkg", "tool", []string{"a"}, true, "npm:pkg"},
		"npx --package=": {stdio("npx", "--package=pkg", "tool", "a"), "npm:pkg", "tool", []string{"a"}, true, "npm:pkg"},
		"cmd /c":         {stdio("cmd", "/c", "npx", "-y", "@scope/pkg@^2"), "npm:@scope/pkg@^2", "", nil, false, "npm:@scope/pkg"},
		"cmd.exe /c":     {stdio("cmd.exe", "/c", "npx", "pkg"), "npm:pkg", "", nil, true, "npm:pkg"},
		"bunx":           {stdio("bunx", "pkg"), "npm:pkg", "", nil, true, "npm:pkg"},
		"pnpm dlx":       {stdio("pnpm", "dlx", "pkg", "--a"), "npm:pkg", "", []string{"--a"}, true, "npm:pkg"},
		"uvx":            {stdio("uvx", "mcp-server-fetch", "--x"), "pypi:mcp-server-fetch", "", []string{"--x"}, true, "pypi:mcp-server-fetch"},
		"uvx pinned":     {stdio("uvx", "pkg==1.0"), "pypi:pkg==1.0", "", nil, false, "pypi:pkg"},
		"uvx --from":     {stdio("uvx", "--from", "my-pkg", "my-tool", "a"), "pypi:my-pkg", "my-tool", []string{"a"}, true, "pypi:my-pkg"},
		"pipx run":       {stdio("pipx", "run", "mcp-server-fetch"), "pypi:mcp-server-fetch", "", nil, true, "pypi:mcp-server-fetch"},
	} {
		ts := Translate(c.s)
		if ts.Skipped != "" || ts.MCP.Package != c.pkg || ts.MCP.Bin != c.bin || !slices.Equal(ts.MCP.Args, c.args) ||
			ts.WantVersion != c.want || ts.MergeKey != c.mergeKey {
			t.Errorf("%s: %+v", name, ts)
		}
		if _, err := spec.ParsePackage(ts.MCP.Package); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTranslateCatalogNetwork(t *testing.T) {
	ts := Translate(stdio("npx", "-y", "@modelcontextprotocol/server-github"))
	if ts.MCP.Network == nil || !slices.Equal(*ts.MCP.Network, []string{"api.github.com"}) {
		t.Fatalf("network: %v", ts.MCP.Network)
	}
	u := Translate(stdio("npx", "-y", "unknown-mcp"))
	if u.MCP.Network == nil || len(*u.MCP.Network) != 0 || !strings.Contains(strings.Join(u.Caveats, " "), "hac egress suggest") {
		t.Fatalf("unknown: %+v", u)
	}
}

func TestTranslateDocker(t *testing.T) {
	ts := Translate(stdio("docker", "run", "-i", "--rm", "-e", "GITHUB_TOKEN", "-e", "MODE=ro", "-v", "/x:/y",
		"ghcr.io/x/y@sha256:0000000000000000000000000000000000000000000000000000000000000000", "--stdio"))
	if ts.MCP.Image != "ghcr.io/x/y@sha256:0000000000000000000000000000000000000000000000000000000000000000" ||
		!slices.Equal(ts.MCP.Args, []string{"--stdio"}) || ts.MCP.Env["MODE"] != "ro" {
		t.Fatalf("docker: %+v", ts)
	}
	s, ok := secretNamed(ts, "GITHUB_TOKEN")
	if !ok || s.Source.Env != "GITHUB_TOKEN" || !slices.Contains(ts.MCP.Secrets, "GITHUB_TOKEN") {
		t.Fatalf("docker secret: %+v", ts.Secrets)
	}
	if len(ts.Caveats) != 2 || !strings.Contains(ts.Caveats[0]+ts.Caveats[1], "-v") { // -v and unknown network
		t.Fatalf("caveats: %q", ts.Caveats)
	}
}

func TestTranslateCommand(t *testing.T) {
	ts := Translate(stdio("./scripts/mcp.sh", "a"))
	if ts.MCP.Command != "./scripts/mcp.sh" || !slices.Equal(ts.MCP.Args, []string{"a"}) || !strings.Contains(strings.Join(ts.Caveats, " "), "harness/tools/") {
		t.Fatalf("script: %+v", ts)
	}
	h := Translate(stdio("harness/tools/x"))
	if h.MCP.Command != "./harness/tools/x" || strings.Contains(strings.Join(h.Caveats, " "), "harness/tools/") {
		t.Fatalf("harness script: %+v", h)
	}
	for _, s := range []Server{stdio("node", "/home/u/server.js"), stdio("/usr/local/bin/foo"), stdio("python", "server.py")} {
		if ts := Translate(s); ts.Skipped == "" {
			t.Errorf("%s %v: not skipped: %+v", s.Command, s.Args, ts)
		}
	}
}

func TestTranslateRemote(t *testing.T) {
	o := Translate(remote("https://mcp.linear.app/mcp", nil))
	if o.MCP.URL != "https://mcp.linear.app/mcp" || o.MCP.Auth != spec.AuthOAuth || o.MergeKey != "url:https://mcp.linear.app/mcp" {
		t.Fatalf("oauth: %+v", o)
	}
	n := Translate(remote("https://unknown.example/mcp", nil))
	if n.MCP.Auth != "" || len(n.Secrets) != 0 {
		t.Fatalf("none: %+v", n)
	}
	h := Translate(remote("https://unknown.example/mcp", map[string]string{"Authorization": "Bearer ${TOKEN}"}))
	if s, ok := secretNamed(h, "TOKEN"); h.MCP.Auth != spec.AuthHeader || h.MCP.Headers["Authorization"] != "Bearer ${TOKEN}" || !ok || s.Source.Env != "TOKEN" {
		t.Fatalf("header: %+v", h)
	}
	c := Translate(Server{Name: "docs", Type: "http", URL: "https://mcp.example.com/mcp", BearerEnv: "DOCS_TOKEN", EnvHeaders: map[string]string{"X-Key": "X_KEY"}})
	if c.MCP.Auth != spec.AuthHeader || c.MCP.Headers["Authorization"] != "Bearer ${DOCS_TOKEN}" || c.MCP.Headers["X-Key"] != "${X_KEY}" ||
		!slices.Equal(c.MCP.Secrets, []string{"DOCS_TOKEN", "X_KEY"}) {
		t.Fatalf("codex: %+v", c)
	}
}

func TestTranslateEnv(t *testing.T) {
	s := stdio("npx", "-y", "pkg")
	s.Env = map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": "${GITHUB_TOKEN}", "OTHER": "${OTHER_VAR:-x}", "API_KEY": "abc123", "FOO": ghp, "MODE": "ro"}
	ts := Translate(s)
	if g, ok := secretNamed(ts, "GITHUB_PERSONAL_ACCESS_TOKEN"); !ok || g.Source.Env != "GITHUB_TOKEN" || g.Literal {
		t.Fatalf("env ref: %+v", ts.Secrets)
	}
	if o, ok := secretNamed(ts, "OTHER"); !ok || o.Source.Env != "OTHER_VAR" {
		t.Fatalf("env ref with default: %+v", ts.Secrets)
	}
	for _, n := range []string{"API_KEY", "FOO"} {
		l, ok := secretNamed(ts, n)
		if !ok || !l.Literal || l.Source.Keychain == nil || *l.Source.Keychain != (spec.Keychain{Service: "hac", Account: n}) {
			t.Fatalf("literal %s: %+v", n, ts.Secrets)
		}
	}
	if len(ts.MCP.Env) != 1 || ts.MCP.Env["MODE"] != "ro" {
		t.Fatalf("env: %v", ts.MCP.Env)
	}
	if !slices.Equal(ts.MCP.Secrets, []string{"API_KEY", "FOO", "GITHUB_PERSONAL_ACCESS_TOKEN", "OTHER"}) {
		t.Fatalf("secrets: %v", ts.MCP.Secrets)
	}
}

// Review Focus 1: no literal secret survives translation.
func TestTranslateDropsLiterals(t *testing.T) {
	cases := []Server{
		remote("https://unknown.example/mcp", map[string]string{"Authorization": "Bearer " + ghp}),
		stdio("npx", "-y", "pkg", "--token", ghp),
		remote("https://user:"+ghp+"@unknown.example/mcp", nil),
	}
	for i, s := range cases {
		ts := Translate(s)
		b, _ := yaml.Marshal(ts)
		if strings.Contains(string(b), ghp) || strings.Contains(strings.Join(ts.Caveats, " "), ghp) {
			t.Errorf("case %d leaks the literal: %s", i, b)
		}
		if len(ts.Caveats) == 0 {
			t.Errorf("case %d: no caveat", i)
		}
	}
	a := Translate(cases[0])
	if v := a.MCP.Headers["Authorization"]; !strings.HasPrefix(v, "Bearer ${") || a.MCP.Auth != spec.AuthHeader {
		t.Fatalf("literal header: %+v", a.MCP)
	}
	if b := Translate(cases[1]); !slices.Equal(b.MCP.Args, []string{"--token"}) || !strings.Contains(strings.Join(b.Caveats, " "), "4") {
		t.Fatalf("literal arg: %+v", b)
	}
	if c := Translate(cases[2]); c.MCP.URL != "https://unknown.example/mcp" {
		t.Fatalf("userinfo: %+v", c.MCP)
	}
}
