package policy

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func check(t *testing.T, files map[string]string) []spec.Violation {
	t.Helper()
	fsys := fstest.MapFS{}
	for k, v := range files {
		fsys[k] = &fstest.MapFile{Data: []byte(v)}
	}
	lr, err := spec.Load(fsys, "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r, vs := spec.Merge(lr, nil)
	if len(vs) != 0 {
		t.Fatal(vs)
	}
	return Check(r, fsys)
}

func has(vs []spec.Violation, rule, path string) bool {
	for _, v := range vs {
		if v.Rule == rule && (path == "" || v.Path == path) {
			return true
		}
	}
	return false
}

func TestWildcardExec(t *testing.T) {
	for allow, want := range map[string]bool{
		"Bash(npm test)":   false,
		"Bash(python:*)":   true,
		"Bash(*)":          true,
		"Bash(npm run *)":  true,
		"mcp__github__get": false,
	} {
		vs := check(t, map[string]string{"harness.yaml": "version: 1\npermissions: { allow: [\"" + allow + "\"] }\n"})
		if got := has(vs, "policy.wildcard-exec", ""); got != want {
			t.Errorf("%s: got %v want %v (%v)", allow, got, want, vs)
		}
	}
}

func TestMCPNetworkDeclared(t *testing.T) {
	ok := check(t, map[string]string{"harness.yaml": "version: 1\nmcp:\n  a: { image: \"x@sha256:1\", network: [] }\n"})
	if has(ok, "policy.mcp-network", "") {
		t.Fatalf("empty network flagged: %v", ok)
	}
	bad := check(t, map[string]string{"harness.yaml": "version: 1\nmcp:\n  a: { image: \"x@sha256:1\" }\n"})
	if !has(bad, "policy.mcp-network", "mcp.a.network") {
		t.Fatalf("missing network not flagged: %v", bad)
	}
}

func TestSecretLiteral(t *testing.T) {
	tok := "ghp_" + strings.Repeat("a", 36)
	vs := check(t, map[string]string{"harness.yaml": "version: 1\n", "harness/rules/a.md": "token " + tok + "\n"})
	if !has(vs, "policy.secret-literal", "harness/rules/a.md") {
		t.Fatalf("secret not flagged: %v", vs)
	}
	clean := check(t, map[string]string{"harness.yaml": "version: 1\n", "harness/rules/a.md": "ghp_short\n"})
	if has(clean, "policy.secret-literal", "") {
		t.Fatalf("false positive: %v", clean)
	}
	inYAML := check(t, map[string]string{"harness.yaml": "version: 1\n# sk-ant-" + strings.Repeat("x", 30) + "\n"})
	if !has(inYAML, "policy.secret-literal", "harness.yaml") {
		t.Fatalf("secret in yaml not flagged: %v", inYAML)
	}
}

func TestRegistryInEgress(t *testing.T) {
	vs := check(t, map[string]string{"harness.yaml": "version: 1\nnetwork: { egress: [registry.npmjs.org], registries: [registry.npmjs.org] }\n"})
	if !has(vs, "policy.registry-in-egress", "") {
		t.Fatalf("not flagged: %v", vs)
	}
	ok := check(t, map[string]string{"harness.yaml": "version: 1\nnetwork: { egress: [api.anthropic.com], registries: [registry.npmjs.org] }\n"})
	if has(ok, "policy.registry-in-egress", "") {
		t.Fatalf("false positive: %v", ok)
	}
}

func TestWildcardExecBareAndInner(t *testing.T) {
	for _, allow := range []string{"Bash", "Bash(python*)", "Bash(git ?ush)"} {
		vs := check(t, map[string]string{"harness.yaml": "version: 1\npermissions: { allow: [\"" + allow + "\"] }\n"})
		if !has(vs, "policy.wildcard-exec", "") {
			t.Errorf("%s not flagged", allow)
		}
	}
}

func TestUnprotectedSource(t *testing.T) {
	vs := check(t, map[string]string{
		"harness.yaml": "version: 1\ninstructions: [docs/x.md]\nhooks:\n  pre_tool: [{ match: Bash, run: scripts/h.sh }]\n",
		"docs/x.md":    "x",
		"scripts/h.sh": "#!/bin/sh",
	})
	if !has(vs, "policy.unprotected-source", "instructions") || !has(vs, "policy.unprotected-source", "hooks.pre_tool") {
		t.Fatalf("violations = %v", vs)
	}
	ok := check(t, map[string]string{"harness.yaml": "version: 1\ninstructions: [AGENTS.md, harness/r.md]\n", "AGENTS.md": "a", "harness/r.md": "r"})
	if has(ok, "policy.unprotected-source", "") {
		t.Fatalf("false positive: %v", ok)
	}
}

func TestLocalUnpinnedImage(t *testing.T) {
	for img, want := range map[string]bool{
		"x:latest":                            true,
		"x@sha256:" + strings.Repeat("a", 64): false,
	} {
		fsys := fstest.MapFS{
			"harness.yaml":       {Data: []byte("version: 1\n")},
			"harness.local.yaml": {Data: []byte("version: 1\nmcp:\n  m: { image: \"" + img + "\", network: [] }\n")},
		}
		team, _ := spec.Load(fsys, "harness.yaml")
		local, err := spec.Load(fsys, "harness.local.yaml")
		if err != nil {
			t.Fatal(err)
		}
		r, _ := spec.Merge(team, local)
		if got := has(Check(r, fsys), "local.unpinned", "mcp.m.image"); got != want {
			t.Errorf("%s: got %v", img, got)
		}
	}
}

func TestPolicyNetworkInvalid(t *testing.T) {
	vs := check(t, map[string]string{"harness.yaml": `version: 1
agents: { claude-code: { version: "2.x" } }
network: { egress: ["https://x.com"], registries: ["registry.npmjs.org/x"] }
mcp:
  gh: { image: "ghcr.io/x/y:1", network: ["10.0.0.1"] }
`})
	for _, p := range []string{"network.egress[0]", "network.registries[0]", "mcp.gh.network[0]"} {
		if !has(vs, "network.invalid", p) {
			t.Errorf("want network.invalid at %s, got %v", p, vs)
		}
	}
}

func TestPolicyMCPName(t *testing.T) {
	vs := check(t, map[string]string{"harness.yaml": `version: 1
agents: { claude-code: { version: "2.x" } }
mcp:
  GitHub: { image: "ghcr.io/x/y:1", network: [] }
`})
	if !has(vs, "policy.mcp-name", "mcp.GitHub") {
		t.Fatalf("want policy.mcp-name, got %v", vs)
	}
}

func TestPolicyReservedHarnessName(t *testing.T) {
	vs := check(t, map[string]string{"harness.yaml": `version: 1
agents: { claude-code: { version: "2.x" } }
mcp:
  harness: { image: "ghcr.io/x/y:1", network: [] }
`})
	if !has(vs, "policy.mcp-name", "mcp.harness") {
		t.Fatalf("want policy.mcp-name, got %v", vs)
	}
}

func seedYAML(entries string) map[string]string {
	return map[string]string{"harness.yaml": "version: 1\nagents: { claude-code: { version: \"2.x\" } }\nworkspace:\n  seed: [" + entries + "]\n"}
}

func TestSeedSecretNames(t *testing.T) {
	for entry, bad := range map[string]bool{
		"{.env.example: .env}":     false,
		"{.env: .env}":             true,
		".env.local":               true,
		"certs/dev.PEM":            true,
		"config/credentials.yml":   true,
		"config/local.yml":         false,
		"id_ed25519":               true,
		"{.env.sample: .env}":      false,
		"{config/a.yml: .env.dev}": true,
	} {
		if got := has(check(t, seedYAML(entry)), "policy.seed-secret", ""); got != bad {
			t.Errorf("%s: violation %v, want %v", entry, got, bad)
		}
	}
}

func TestSeedPaths(t *testing.T) {
	for _, entry := range []string{"../x", "/etc/x", ".git/config", ".hac/x", "CLAUDE.md", "{a.yml: ../b}"} {
		if !has(check(t, seedYAML(entry)), "policy.seed-path", "") {
			t.Errorf("%s accepted", entry)
		}
	}
}
