package plan

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/rendertest"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func snap(t *testing.T, c string) Snapshot {
	t.Helper()
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "render", "testdata", "in", c))
	files := map[string]render.FileSet{"claude-code": {"/x": []byte("x")}}
	return Build(r, files, []render.Warning{{Agent: "codex", Feature: "permissions", Msg: "m"}}, fsys, nil)
}

func find(cs []Change, kind, key string) *Change {
	for i := range cs {
		if cs[i].Kind == kind && cs[i].Key == key {
			return &cs[i]
		}
	}
	return nil
}

func TestDiffEmptyToFull(t *testing.T) {
	cs := Diff(Snapshot{}, snap(t, "full"))
	for _, k := range []string{"allow:Bash(npm test)", "egress:mcp:github:api.github.com", "registry:registry.npmjs.org", "mcp:postgres", "context:AGENTS.md", "file:claude-code:/x"} {
		if find(cs, "added", k) == nil {
			t.Errorf("no added %s in %v", k, cs)
		}
	}
}

func TestDiffNoChange(t *testing.T) {
	s := snap(t, "full")
	if cs := Diff(s, s); len(cs) != 0 {
		t.Fatalf("changes = %v", cs)
	}
}

func TestDiffLocalFlag(t *testing.T) {
	cs := Diff(Snapshot{}, snap(t, "local-layer"))
	c := find(cs, "added", "mcp:scratch")
	if c == nil || !c.Local {
		t.Fatalf("scratch change = %+v", c)
	}
	if g := find(cs, "added", "mcp:github"); g == nil || g.Local {
		t.Fatalf("github change = %+v", g)
	}
	var buf bytes.Buffer
	FormatText(&buf, cs, snap(t, "local-layer"))
	if !strings.Contains(buf.String(), "local: + mcp:scratch") {
		t.Fatalf("text:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "warning: codex: permissions: m") {
		t.Fatalf("no warning line:\n%s", buf.String())
	}
}

func TestContextTokens(t *testing.T) {
	if got := tokens(10); got != 3 {
		t.Fatalf("tokens(10) = %d", got)
	}
	s := snap(t, "full")
	for _, c := range s.Context {
		if c.Source == "harness/rules/safety.md" && c.Tokens != 5 { // 18 bytes
			t.Fatalf("safety tokens = %d", c.Tokens)
		}
	}
}

func TestFormatJSONStable(t *testing.T) {
	s := snap(t, "full")
	cs := Diff(Snapshot{}, s)
	var a, b bytes.Buffer
	if err := FormatJSON(&a, cs, s); err != nil {
		t.Fatal(err)
	}
	_ = FormatJSON(&b, cs, s)
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("unstable json")
	}
}

func TestNoChangesText(t *testing.T) {
	var buf bytes.Buffer
	FormatText(&buf, nil, Snapshot{})
	if strings.TrimSpace(buf.String()) != "No changes." {
		t.Fatalf("got %q", buf.String())
	}
}

func TestPlanShowsHooksSecretsMounts(t *testing.T) {
	cs := Diff(Snapshot{}, snap(t, "full"))
	for _, k := range []string{"hook:Bash:harness/hooks/block-dangerous.sh", "mcp-secret:github:GITHUB_TOKEN"} {
		if find(cs, "added", k) == nil {
			t.Errorf("no added %s", k)
		}
	}
}

func TestPinsFromLock(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "render", "testdata", "in", "minimal"))
	l := &lock.Lock{Agents: map[string]lock.AgentPin{"codex": {Range: "0.x", Package: "@openai/codex", Version: "0.9.1"}}}
	s := Build(r, nil, nil, fsys, l)
	if c := find(Diff(Snapshot{}, s), "added", "pin:agent:codex"); c == nil || c.New != "@openai/codex@0.9.1" {
		t.Fatalf("pin change = %+v", c)
	}
}

func TestSnapshotAuth(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "render", "testdata", "in", "minimal"))
	r.Effective.Auth = map[string]spec.AuthChoice{"codex": {Method: "api_key", Secret: "OPENAI_KEY"}}
	r.Effective.Secrets = map[string]spec.SecretSource{"OPENAI_KEY": {Keychain: &spec.Keychain{Service: "openai", Account: "work"}}}
	r.Origin["auth.codex"] = spec.LayerLocal
	s := Build(r, map[string]render.FileSet{}, nil, fsys, nil)
	if s.Auth["codex"] != "api_key secret=OPENAI_KEY (keychain)" || s.Auth["claude-code"] != "subscription profile=default" {
		t.Fatalf("auth = %v", s.Auth)
	}
	if strings.Join(s.Egress["auth:codex"], ",") != "api.openai.com" || len(s.Egress["auth:claude-code"]) != 3 {
		t.Fatalf("egress = %v", s.Egress)
	}
	local := strings.Join(s.Local, ",")
	if !strings.Contains(local, "auth:codex") || !strings.Contains(local, "egress:auth:codex:api.openai.com") || strings.Contains(local, "auth:claude-code") {
		t.Fatalf("local = %v", s.Local)
	}
	if find(Diff(Snapshot{}, s), "added", "auth:codex") == nil {
		t.Fatal("auth not in diff")
	}
}

func TestSnapshotMCPKinds(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "render", "testdata", "in", "minimal"))
	nw := []string{"linear.app"}
	r.Effective.MCP = map[string]spec.MCP{
		"gh":     {Package: "npm:x@^1"},
		"linear": {URL: "https://mcp.linear.app/mcp", Auth: "oauth", Network: &nw},
		"relay":  {URL: "https://r.test/mcp", Auth: "header"},
		"img":    {Image: "ghcr.io/x@sha256:1"},
	}
	l := &lock.Lock{Packages: map[string]lock.PackagePin{"mcp:gh": {Package: "npm:x@^1", Version: "1.4.2"}}}
	s := Build(r, map[string]render.FileSet{}, nil, fsys, l)
	for k, want := range map[string]string{
		"gh": "package npm:x@^1 (1.4.2)", "linear": "url https://mcp.linear.app/mcp auth=oauth",
		"relay": "url https://r.test/mcp auth=header", "img": "image ghcr.io/x@sha256:1",
	} {
		if s.MCP[k] != want {
			t.Errorf("MCP[%s] = %q, want %q", k, s.MCP[k], want)
		}
	}
	if got := strings.Join(s.Egress["agent:mcp:linear"], ","); got != "linear.app,mcp.linear.app" {
		t.Errorf("agent egress for oauth = %q", got)
	}
	if _, ok := s.Egress["mcp:linear"]; ok {
		t.Error("oauth MCP has its own egress")
	}
}
