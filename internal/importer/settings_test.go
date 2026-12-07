package importer

import (
	"slices"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestSettingsPermissions(t *testing.T) {
	src := Sources{
		Team:     Settings{Allow: []string{"Bash(npm test)", "Bash(*)"}, Deny: []string{"Bash(rm -rf *)"}, Ask: []string{"Bash(git push)"}},
		Personal: Settings{Allow: []string{"mcp__mine__search", "mcp__moved__get", "Bash(make deploy)"}, Deny: []string{"WebFetch"}},
	}
	servers := []Placed{{Translated: Translated{Name: "mine"}, Layer: Personal}, {Translated: Translated{Name: "moved"}, Layer: Team, Moved: true}}
	d := ConvertSettings(src, servers, fstest.MapFS{}, AgentVersions{"claude-code": "2.x", "codex": "0.x"})
	if !slices.Equal(d.Team.Allow, []string{"Bash(npm test)", "Bash(*)", "mcp__moved__get"}) || !slices.Equal(d.Team.Deny, []string{"Bash(rm -rf *)"}) {
		t.Fatalf("team: %+v", d.Team)
	}
	if !slices.Equal(d.Personal.Allow, []string{"mcp__mine__search"}) || !slices.Equal(d.Personal.Deny, []string{"WebFetch"}) {
		t.Fatalf("personal: %+v", d.Personal)
	}
	for _, s := range []string{"Bash(git push)", "Bash(*)", "Bash(make deploy)"} {
		if !hasNote(d.Notes, s) {
			t.Errorf("no note for %s: %+v", s, d.Notes)
		}
	}
}

func TestSettingsHooks(t *testing.T) {
	src := Sources{
		Team: Settings{Hooks: []HookCmd{
			{Event: "PreToolUse", Matcher: "Bash", Command: "./scripts/check.sh --x", Origin: Origin{File: ".claude/settings.json", Key: "hooks.PreToolUse"}},
			{Event: "PreToolUse", Matcher: "Edit|Write", Command: "npm run lint", Origin: Origin{File: ".codex/hooks.json", Key: "hooks.PreToolUse"}},
		}},
		Personal: Settings{Hooks: []HookCmd{{Event: "PreToolUse", Matcher: "", Command: "echo hi",
			Origin: Origin{File: "~/.claude/settings.json", Key: "hooks.PreToolUse", Layer: Personal}}}},
	}
	d := ConvertSettings(src, nil, fstest.MapFS{}, AgentVersions{})
	if len(d.Hooks) != 3 {
		t.Fatalf("hooks: %+v", d.Hooks)
	}
	h := d.Hooks[0]
	if h.Path != "harness/hooks/pre_tool-1.sh" || string(h.Body) != "#!/bin/sh\n./scripts/check.sh --x\n" ||
		h.Rule != (spec.HookRule{Match: "Bash", Run: "./harness/hooks/pre_tool-1.sh"}) || h.Layer != Team ||
		h.Comment != "from .claude/settings.json: hooks.PreToolUse" {
		t.Fatalf("hook 1: %+v", h)
	}
	if d.Hooks[1].Path != "harness/hooks/pre_tool-2.sh" || d.Hooks[2].Path != "harness/local/hooks/pre_tool-1.sh" || d.Hooks[2].Layer != Personal ||
		d.Hooks[2].Rule.Match != "*" {
		t.Fatalf("hooks 2,3: %+v", d.Hooks[1:])
	}
}

func TestSettingsModel(t *testing.T) {
	src := Sources{Team: Settings{Model: map[string]string{"claude-code": "opus"}}, Personal: Settings{Model: map[string]string{"codex": "gpt-5.5"}}}
	d := ConvertSettings(src, nil, fstest.MapFS{}, AgentVersions{})
	if d.Model[Team]["claude-code"] != "opus" || d.Model[Personal]["codex"] != "gpt-5.5" {
		t.Fatalf("model: %+v", d.Model)
	}
}

func TestSettingsEnv(t *testing.T) {
	src := Sources{Team: Settings{Env: map[string]string{"DATABASE_URL": "postgres://u:p@h/db"}}}
	d := ConvertSettings(src, nil, fstest.MapFS{}, AgentVersions{})
	if !hasNote(d.Notes, "DATABASE_URL") || !hasNote(d.Notes, "5c") || hasNote(d.Notes, "postgres://") {
		t.Fatalf("env notes: %+v", d.Notes)
	}
}

func TestSettingsRegistries(t *testing.T) {
	repo := fstest.MapFS{"package-lock.json": {}, "go.mod": {}, "api/pyproject.toml": {}, "Cargo.toml": {}, "deep/a/b/yarn.lock": {}}
	d := ConvertSettings(Sources{}, nil, repo, AgentVersions{})
	want := []string{"files.pythonhosted.org", "index.crates.io", "proxy.golang.org", "pypi.org", "registry.npmjs.org", "static.crates.io"}
	if !slices.Equal(d.Registries, want) {
		t.Fatalf("registries: %v", d.Registries)
	}
	d = ConvertSettings(Sources{}, nil, fstest.MapFS{"web/pnpm-lock.yaml": {}, "requirements-dev.txt": {}}, AgentVersions{})
	if !slices.Equal(d.Registries, []string{"files.pythonhosted.org", "pypi.org", "registry.npmjs.org"}) {
		t.Fatalf("registries 2: %v", d.Registries)
	}
}

func TestSettingsAgents(t *testing.T) {
	d := ConvertSettings(Sources{}, nil, fstest.MapFS{}, AgentVersions{"claude-code": "2.x", "codex": ""})
	if d.Agents["claude-code"].Version != "2.x" || d.Agents["codex"].Version != "0.x" || !hasNote(d.Notes, "codex") {
		t.Fatalf("agents: %+v notes %+v", d.Agents, d.Notes)
	}
}
