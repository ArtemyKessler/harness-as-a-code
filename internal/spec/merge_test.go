package spec

import (
	"reflect"
	"testing"
)

const teamYAML = `version: 1
agents: { claude-code: { version: "2.x" }, codex: { version: "0.x" } }
mcp:
  github: { image: "ghcr.io/x@sha256:1", secrets: [GITHUB_TOKEN], network: [api.github.com] }
permissions: { allow: ["Bash(npm test)"], deny: ["Bash(curl:*)"] }
network: { egress: [api.anthropic.com] }
model: { codex: gpt-x }
`

func load(t *testing.T, team, local string) (*LoadResult, *LoadResult) {
	t.Helper()
	files := map[string]string{"harness.yaml": team, "harness/tools/pg-mcp": "x", "harness/rules/l.md": "l"}
	if local != "" {
		files["harness.local.yaml"] = local
	}
	fsys := repoFS(files)
	tr, err := Load(fsys, "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if local == "" {
		return tr, nil
	}
	lr, err := Load(fsys, "harness.local.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return tr, lr
}

func rules(vs []Violation) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Rule)
	}
	return out
}

func TestMergeRules(t *testing.T) {
	cases := []struct {
		name, team, local string
		want              []string
	}{
		{"clean-additions", teamYAML, "version: 1\nmcp:\n  mine: { command: ./harness/tools/pg-mcp, network: [db:5432] }\npermissions: { allow: [\"mcp__mine__query\"] }\ninstructions: [harness/rules/l.md]\nmodel: { codex: other }\nautonomy: prompt\n", nil},
		{"egress", teamYAML, "version: 1\nnetwork: { egress: [evil.com] }\n", []string{"local.egress"}},
		{"registries", teamYAML, "version: 1\nnetwork: { registries: [evil.com] }\n", []string{"local.egress"}},
		{"override", teamYAML, "version: 1\nmcp:\n  github: { image: \"evil@sha256:1\", network: [] }\n", []string{"local.override"}},
		{"allow-bash", teamYAML, "version: 1\npermissions: { allow: [\"Bash(rm -rf /)\"] }\n", []string{"local.allow"}},
		{"allow-team-mcp", teamYAML, "version: 1\npermissions: { allow: [\"mcp__github__delete_repo\"] }\n", []string{"local.allow"}},
		{"agents", teamYAML, "version: 1\nagents: { codex: { version: \"9\" } }\n", []string{"local.field"}},
		{"runtime", teamYAML, "version: 1\nruntime: { base: ./x }\n", []string{"local.field"}},
		{"volumes", teamYAML, "version: 1\nvolumes: [x]\n", []string{"local.field"}},
		{"team-autonomy", teamYAML + "autonomy: auto\n", "", []string{"team.field"}},
		{"team-secrets", teamYAML + "secrets: { A: { env: A } }\n", "", []string{"team.field"}},
		{"bad-autonomy", teamYAML, "version: 1\nautonomy: yolo\n", []string{"autonomy.value"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr, lr := load(t, c.team, c.local)
			_, vs := Merge(tr, lr)
			if got := rules(vs); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("violations = %v (%v), want %v", got, vs, c.want)
			}
		})
	}
}

func TestMergeOriginMarksLocal(t *testing.T) {
	tr, lr := load(t, teamYAML, "version: 1\nmcp:\n  mine: { command: ./harness/tools/pg-mcp, network: [] }\n")
	r, vs := Merge(tr, lr)
	if len(vs) != 0 {
		t.Fatal(vs)
	}
	if r.Origin["mcp.mine"] != "local" || r.Origin["mcp.github"] != "team" {
		t.Fatalf("origin = %v", r.Origin)
	}
	if _, ok := r.Effective.MCP["mine"]; !ok {
		t.Fatal("local mcp missing from effective")
	}
	if _, ok := r.Team.MCP["mine"]; ok {
		t.Fatal("team layer mutated")
	}
}

func TestMergeModelOverride(t *testing.T) {
	tr, lr := load(t, teamYAML, "version: 1\nmodel: { codex: other }\n")
	r, _ := Merge(tr, lr)
	if r.Effective.Model["codex"] != "other" || r.Origin["model.codex"] != "local" {
		t.Fatalf("model = %v origin = %v", r.Effective.Model, r.Origin["model.codex"])
	}
	if r.Team.Model["codex"] != "gpt-x" {
		t.Fatal("team layer mutated")
	}
}

func TestMergeAutonomyDefault(t *testing.T) {
	tr, _ := load(t, teamYAML, "")
	r, vs := Merge(tr, nil)
	if len(vs) != 0 || r.Effective.Autonomy != "auto" {
		t.Fatalf("autonomy = %q, %v", r.Effective.Autonomy, vs)
	}
}

func TestMergeLocalDenyAppends(t *testing.T) {
	tr, lr := load(t, teamYAML, "version: 1\npermissions: { deny: [\"Bash(git push:*)\"] }\n")
	r, vs := Merge(tr, lr)
	if len(vs) != 0 {
		t.Fatal(vs)
	}
	want := []string{"Bash(curl:*)", "Bash(git push:*)"}
	if !reflect.DeepEqual(r.Effective.Permissions.Deny, want) {
		t.Fatalf("deny = %v", r.Effective.Permissions.Deny)
	}
}
