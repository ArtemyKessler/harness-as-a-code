package importer

import (
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

type answers []int

func (a *answers) Choose(q string, opts []string, def int) int {
	if len(*a) == 0 {
		return def
	}
	v := (*a)[0]
	*a = (*a)[1:]
	return v
}

func tr(name, file string, l Layer, s Server) Translated {
	s.Name, s.Origin = name, Origin{File: file, Key: name, Layer: l}
	return Translate(s)
}

func placed(m Merged, name string) (Placed, bool) {
	for _, p := range m.Servers {
		if p.Name == name {
			return p, true
		}
	}
	return Placed{}, false
}

func notesHave(ns []Note, sub string) bool { return hasNote(ns, sub) }

func TestMergeSameKey(t *testing.T) {
	m := Merge([]Translated{
		tr("github", ".mcp.json", Team, stdio("npx", "-y", "@modelcontextprotocol/server-github", "--toolsets", "repos")),
		tr("gh", "~/.codex/config.toml", Personal, stdio("npx", "-y", "@modelcontextprotocol/server-github")),
	}, Defaults{})
	if len(m.Servers) != 1 {
		t.Fatalf("servers: %+v", m.Servers)
	}
	p, ok := placed(m, "github")
	if !ok || p.Layer != Team || p.Comment != "from .mcp.json: github" {
		t.Fatalf("github: %+v", p)
	}
	if !notesHave(m.Notes, "~/.codex/config.toml") || !notesHave(m.Notes, "args") {
		t.Fatalf("notes: %+v", m.Notes)
	}
}

func TestMergeSameNameDifferentServer(t *testing.T) {
	m := Merge([]Translated{
		tr("docs", ".mcp.json", Team, stdio("npx", "-y", "docs-a")),
		tr("docs", "~/.claude.json", Personal, stdio("npx", "-y", "docs-b@1.0.0")),
	}, Defaults{})
	if len(m.Servers) != 1 || m.Servers[0].MCP.Package != "npm:docs-a" || !notesHave(m.Notes, "docs-b") {
		t.Fatalf("merged: %+v notes %+v", m.Servers, m.Notes)
	}
}

func TestMergePriority(t *testing.T) {
	m := Merge([]Translated{
		tr("a", "~/.codex/config.toml", Personal, stdio("npx", "pkg@1.0.0", "--codex")),
		tr("b", "~/.claude.json", Personal, stdio("npx", "pkg@1.0.0", "--claude")),
	}, Defaults{})
	if len(m.Servers) != 1 || m.Servers[0].Name != "b" {
		t.Fatalf("claude should win: %+v", m.Servers)
	}
}

func TestMergePersonalWithSecretMovesToTeam(t *testing.T) {
	sec := stdio("npx", "pkg@1.0.0")
	sec.Env = map[string]string{"TOKEN": "${T}"}
	in := []Translated{tr("x", "~/.claude.json", Personal, sec), tr("lin", "~/.claude.json", Personal, remote("https://mcp.linear.app/mcp", nil))}
	m := Merge(in, Defaults{})
	for _, n := range []string{"x", "lin"} {
		p, ok := placed(m, n)
		if !ok || p.Layer != Team || !p.Moved || p.Comment != "from ~/.claude.json (personal): "+n {
			t.Fatalf("%s: %+v", n, p)
		}
	}
	skip := answers{1, 1}
	m = Merge(in, &skip)
	if len(m.Servers) != 0 || !notesHave(m.Notes, "x") || !notesHave(m.Notes, "lin") {
		t.Fatalf("skipped: %+v %+v", m.Servers, m.Notes)
	}
}

func TestMergePersonalUnpinned(t *testing.T) {
	m := Merge([]Translated{tr("p", "~/.claude.json", Personal, stdio("npx", "-y", "pkg"))}, Defaults{})
	p, ok := placed(m, "p")
	if !ok || p.Layer != Personal || !p.WantVersion {
		t.Fatalf("p: %+v", p)
	}
}

// Review Focus 4.
func TestMergeRenamesInvalid(t *testing.T) {
	m := Merge([]Translated{
		tr("my-server", ".mcp.json", Team, stdio("npx", "a@1.0.0")),
		tr("My Server", ".mcp.json", Team, stdio("npx", "b@1.0.0")),
		tr("harness", ".mcp.json", Team, stdio("npx", "c@1.0.0")),
		tr("a_b", ".mcp.json", Team, stdio("npx", "d@1.0.0")),
	}, Defaults{})
	for _, n := range []string{"my-server", "my-server-2", "harness-mcp", "a-b"} {
		if _, ok := placed(m, n); !ok {
			t.Errorf("no %s in %+v", n, m.Servers)
		}
	}
	for _, p := range m.Servers {
		if _, err := spec.MCPServiceName(p.Name); err != nil || p.Name == "harness" {
			t.Errorf("invalid name %q", p.Name)
		}
	}
	if !notesHave(m.Notes, "My Server") || !notesHave(m.Notes, "a_b") {
		t.Fatalf("renames not noted: %+v", m.Notes)
	}
}

func TestMergeSkippedNoted(t *testing.T) {
	m := Merge([]Translated{tr("n", ".mcp.json", Team, stdio("node", "/x/server.js"))}, Defaults{})
	if len(m.Servers) != 0 || !notesHave(m.Notes, "n") || !strings.Contains(m.Notes[0].Text, "не перенесён") {
		t.Fatalf("%+v", m)
	}
}
