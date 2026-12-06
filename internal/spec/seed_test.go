package spec

import (
	"slices"
	"strings"
	"testing"
)

func TestSeedYAMLForms(t *testing.T) {
	tr, _ := load(t, teamYAML+"workspace:\n  seed: [config/local.yml, {.env.example: .env}]\n", "")
	want := []SeedEntry{{From: "config/local.yml", To: "config/local.yml"}, {From: ".env.example", To: ".env"}}
	if !slices.Equal(tr.Harness.Workspace.Seed, want) {
		t.Fatalf("got %+v", tr.Harness.Workspace.Seed)
	}
	fsys := repoFS(map[string]string{"harness.yaml": teamYAML + "workspace:\n  seed: [{a: b, c: d}]\n"})
	if _, err := Load(fsys, "harness.yaml"); err == nil || !strings.Contains(err.Error(), "workspace.seed") {
		t.Fatalf("two-pair entry accepted: %v", err)
	}
}

func TestSeedTeamOnly(t *testing.T) {
	tr, lr := load(t, teamYAML, "version: 1\nworkspace:\n  seed: [config/local.yml]\n")
	_, vs := Merge(tr, lr)
	if !slices.Contains(rules(vs), "local.field") {
		t.Fatalf("got %v", vs)
	}
}
