package importer

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// fixture loads testdata/<dir> into a MapFS; GUARD in .claude/settings.json becomes the hac guard command.
func fixture(t *testing.T, dir string) fstest.MapFS {
	t.Helper()
	m := fstest.MapFS{}
	root := filepath.Join("testdata", dir)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if strings.Contains(string(b), `"GUARD"`) {
			g, _ := json.Marshal(render.GuardCommand)
			b = []byte(strings.Replace(string(b), `"GUARD"`, string(g), 1))
		}
		m[filepath.ToSlash(rel)] = &fstest.MapFile{Data: b}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func readFixture(t *testing.T) Sources {
	t.Helper()
	return Read(fixture(t, "repo"), fixture(t, "home"), "/work/app")
}

func server(t *testing.T, s Sources, file, name string) Server {
	t.Helper()
	for _, sv := range s.Servers {
		if sv.Origin.File == file && sv.Name == name {
			return sv
		}
	}
	t.Fatalf("no server %s in %s; have %+v", name, file, s.Servers)
	return Server{}
}

func TestReadClaudeProjectMCP(t *testing.T) {
	s := readFixture(t)
	g := server(t, s, ".mcp.json", "github")
	if g.Origin != (Origin{File: ".mcp.json", Key: "github", Layer: Team}) || g.Command != "npx" ||
		!slices.Equal(g.Args, []string{"-y", "@modelcontextprotocol/server-github", "--toolsets", "repos"}) ||
		g.Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != "${GITHUB_TOKEN}" || g.Type != "stdio" {
		t.Fatalf("github: %+v", g)
	}
}

func TestReadClaudeUserProjects(t *testing.T) {
	home := fixture(t, "home")
	b := home[".claude.json"].Data
	// the same project spelled with a trailing slash must not be read twice
	b = []byte(strings.Replace(string(b), `"projects": {`, `"projects": { "/work/app/": { "mcpServers": { "dup": { "command": "x" } } },`, 1))
	home[".claude.json"] = &fstest.MapFile{Data: b}
	s := Read(fixture(t, "repo"), home, "/work/app")
	l := server(t, s, "~/.claude.json", "linear")
	if l.Origin.Layer != Personal || l.Type != "http" || l.URL != "https://mcp.linear.app/mcp" {
		t.Fatalf("linear: %+v", l)
	}
	n := server(t, s, "~/.claude.json", "notes")
	if n.Command != "uvx" || n.Origin.Layer != Personal {
		t.Fatalf("notes: %+v", n)
	}
	for _, sv := range s.Servers {
		if sv.Name == "secretproj" {
			t.Fatal("a server of another project was read")
		}
	}
	dups := 0
	for _, sv := range s.Servers {
		if sv.Name == "dup" || sv.Name == "notes" {
			dups++
		}
	}
	if dups != 1 {
		t.Fatalf("project read %d times (want exactly one of /work/app, /work/app/)", dups)
	}
}

func TestReadCodexConfig(t *testing.T) {
	s := readFixture(t)
	d := server(t, s, ".codex/config.toml", "docs")
	if d.Type != "http" || d.URL != "https://mcp.example.com/mcp" || d.BearerEnv != "DOCS_TOKEN" || d.Origin.Layer != Team {
		t.Fatalf("docs: %+v", d)
	}
	sr := server(t, s, "~/.codex/config.toml", "search")
	if sr.EnvHeaders["X-Key"] != "SEARCH_KEY" || sr.Origin.Layer != Personal {
		t.Fatalf("search: %+v", sr)
	}
	if s.Team.Model["codex"] != "gpt-5.5" || s.Personal.Model["codex"] != "gpt-5.5-codex" {
		t.Fatalf("codex model: team %v personal %v", s.Team.Model, s.Personal.Model)
	}
	if !hasNote(s.Team.Other, "approval_policy") {
		t.Fatalf("approval_policy not noted: %+v", s.Team.Other)
	}
}

func hasNote(ns []Note, sub string) bool {
	for _, n := range ns {
		if strings.Contains(n.Text, sub) {
			return true
		}
	}
	return false
}

func TestReadClaudeSettings(t *testing.T) {
	s := readFixture(t)
	if !slices.Equal(s.Team.Allow, []string{"Bash(npm test)", "mcp__github__get_issue"}) ||
		!slices.Equal(s.Team.Deny, []string{"Bash(rm -rf *)"}) || !slices.Equal(s.Team.Ask, []string{"Bash(git push)"}) {
		t.Fatalf("team permissions: %+v", s.Team)
	}
	if s.Team.Model["claude-code"] != "opus" || s.Team.Env["APP_MODE"] != "dev" {
		t.Fatalf("team model/env: %+v", s.Team)
	}
	if len(s.Team.Hooks) != 1 || s.Team.Hooks[0] != (HookCmd{Event: "PreToolUse", Matcher: "Bash", Command: "./scripts/check.sh --strict",
		Origin: Origin{File: ".claude/settings.json", Key: "hooks.PreToolUse", Layer: Team}}) {
		t.Fatalf("hooks: %+v", s.Team.Hooks)
	}
	if !hasNote(s.Team.Other, "PostToolUse") || hasNote(s.Team.Other, "SessionStart") {
		t.Fatalf("other: %+v", s.Team.Other)
	}
	if !slices.Contains(s.Personal.Allow, "mcp__notes__search") || !slices.Contains(s.Personal.Allow, "WebFetch") ||
		s.Personal.Model["claude-code"] != "sonnet" {
		t.Fatalf("personal: %+v", s.Personal)
	}
}

func TestReadMalformedSource(t *testing.T) {
	home := fixture(t, "home")
	home[".claude.json"] = &fstest.MapFile{Data: []byte(`{"mcpServers": {`)}
	s := Read(fixture(t, "repo"), home, "/work/app")
	if !hasNote(s.Problems, "~/.claude.json") {
		t.Fatalf("problems: %+v", s.Problems)
	}
	server(t, s, ".mcp.json", "github")
}

func TestReadPersonalFiles(t *testing.T) {
	s := readFixture(t)
	want := []PersonalFile{{Path: "~/.claude/CLAUDE.md", Kind: "instructions", Agent: "claude-code"},
		{Path: "~/.claude/skills/review", Kind: "skill", Agent: "claude-code"}}
	if !slices.Equal(s.Instructions, want) {
		t.Fatalf("personal files: %+v", s.Instructions)
	}
}
