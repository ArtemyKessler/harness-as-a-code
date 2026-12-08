package policy

import (
	"strings"
	"testing"
)

const devEnvBase = `version: 1
services:
  db:
    image: postgres:16
    env:
      POSTGRES_PASSWORD: ${gen.pg_admin}
    ready: [pg_isready, -U, postgres]
    data: /var/lib/postgresql/data
    forward: ["5434:5432"]
generated: [pg_admin, owner]
app_env:
  DATABASE_URL: postgresql://merlin_cs_owner:${gen.owner}@db:5432/merlin_cs
agent_env: [OPENAI_API_KEY]
exec:
  secrets: [LEGACY_DATABASE_URL, FACEIT_API_KEY]
  network: [host.docker.internal:5433, open.faceit.com]
`

func TestDevEnvPolicy(t *testing.T) {
	if vs := checkDevEnvOnly(t, devEnvBase); len(vs) != 0 {
		t.Fatalf("example: %v", vs)
	}
	cases := []struct{ name, from, to, rule string }{
		{"gen.ref", "${gen.owner}@db", "${gen.nope}@db", "gen.ref"},
		{"dollar", "${gen.owner}@db", "pass$HOME@db", "gen.dollar"},
		{"literal", "${gen.owner}@db", "sk-proj-abcdefghijklmnopqrstuvwx@db", "env.secret-literal"},
		{"reserved app", "  DATABASE_URL:", "  HTTP_PROXY:", "env.reserved"},
		{"reserved agent", "agent_env: [OPENAI_API_KEY]", "agent_env: [HAC_X]", "env.reserved"},
		{"overlap", "agent_env: [OPENAI_API_KEY]", "agent_env: [FACEIT_API_KEY]", "env.overlap"},
		{"name", "secrets: [LEGACY_DATABASE_URL,", "secrets: [lower,", "env.name"},
		{"svc Agent", "  db:\n", "  Agent:\n", "service.name"},
		{"svc exec", "  db:\n", "  exec:\n", "service.name"},
		{"svc mcp-", "  db:\n", "  mcp-db:\n", "service.name"},
		{"svc svc-", "  db:\n", "  svc-x:\n", "service.name"},
		{"data", "data: /var/lib/postgresql/data", "data: rel/path", "service.path"},
		{"fwd 2222", `forward: ["5434:5432"]`, `forward: ["2222:22"]`, "service.forward"},
		{"fwd bad", `forward: ["5434:5432"]`, `forward: ["x"]`, "service.forward"},
		{"image", "image: postgres:16", "image: \"\"", "service.image"},
		{"net", "open.faceit.com]", "\"bad host\"]", "exec.network"},
	}
	for _, c := range cases {
		y := strings.Replace(devEnvBase, c.from, c.to, 1)
		if y == devEnvBase {
			t.Fatalf("%s: replace did nothing", c.name)
		}
		if vs := checkDevEnvOnly(t, y); !hasDevRule(vs, c.rule) {
			t.Errorf("%s: want %s, got %v", c.name, c.rule, vs)
		}
	}
	two := strings.Replace(devEnvBase, "generated:", "  cache:\n    image: redis:7\n    forward: [\"5434:6379\"]\ngenerated:", 1)
	if vs := checkDevEnvOnly(t, two); !hasDevRule(vs, "service.forward") {
		t.Errorf("duplicate forward: %v", vs)
	}
}

func checkDevEnvOnly(t *testing.T, y string) []string {
	t.Helper()
	var out []string
	for _, v := range check(t, map[string]string{"harness.yaml": y}) {
		out = append(out, v.Rule+" "+v.Path+": "+v.Msg)
	}
	return out
}

func hasDevRule(vs []string, rule string) bool {
	for _, v := range vs {
		if strings.HasPrefix(v, rule+" ") {
			return true
		}
	}
	return false
}

// Final review I1: agent_env shares the personal secrets map with MCP secrets.
func TestDevEnvAgentEnvMCPSecret(t *testing.T) {
	y := strings.Replace(devEnvBase, "agent_env: [OPENAI_API_KEY]", "agent_env: [GITHUB_TOKEN]", 1) +
		"mcp:\n  github: { image: \"ghcr.io/x@sha256:" + strings.Repeat("a", 64) + "\", secrets: [GITHUB_TOKEN], network: [] }\n"
	if vs := checkDevEnvOnly(t, y); !hasDevRule(vs, "env.overlap") {
		t.Fatalf("%v", vs)
	}
}
