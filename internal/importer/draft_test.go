package importer

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var update = flag.Bool("update", false, "rewrite golden files")

var fixtureRegistry = fakeRegistry{"npm:@modelcontextprotocol/server-github": "2.4.1", "pypi:mcp-notes": "1.3.0"}

// pipeline runs the Task 1–5 steps over the fixtures with default answers.
func pipeline(t *testing.T) Inputs {
	t.Helper()
	repo := fixture(t, "repo")
	src := Read(repo, fixture(t, "home"), "/work/app")
	var ts []Translated
	for _, s := range src.Servers {
		ts = append(ts, Translate(s))
	}
	m := Merge(ts, Defaults{})
	servers, _ := PinVersions(m.Servers, fixtureRegistry)
	return Inputs{Servers: servers, Settings: ConvertSettings(src, servers, repo, AgentVersions{"claude-code": "2.x", "codex": "0.x"}),
		Seed: []string{"local.conf"}}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from golden (run with -update):\n%s", name, got)
	}
}

func TestBuildGolden(t *testing.T) {
	d, err := Build(pipeline(t))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "harness.yaml", d.Team)
	golden(t, "harness.local.yaml", d.Local)
}

func draftFS(d Draft) fstest.MapFS {
	m := fstest.MapFS{"harness.yaml": {Data: d.Team}, "harness.local.yaml": {Data: d.Local}, "local.conf": {Data: []byte("x")}}
	for p, b := range d.Files {
		m[p] = &fstest.MapFile{Data: b}
	}
	return m
}

func TestBuildParses(t *testing.T) {
	d, err := Build(pipeline(t))
	if err != nil {
		t.Fatal(err)
	}
	fsys := draftFS(d)
	fsys["harness/tools/tools-mcp"] = &fstest.MapFile{Data: []byte("#!/bin/sh\n"), Mode: 0o755}
	for _, name := range []string{"harness.yaml", "harness.local.yaml"} {
		if _, err := spec.Load(fsys, name); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	_, vs, err := policy.Resolve(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 0 {
		t.Fatalf("violations: %+v", vs)
	}
}

// Review Focus 1.
func TestBuildNoSecretValues(t *testing.T) {
	in := pipeline(t)
	extra := []Server{
		{Name: "lit", Origin: Origin{File: "~/.claude.json", Key: "lit", Layer: Personal}, Type: "stdio", Command: "npx",
			Args: []string{"-y", "pkg@1.0.0", "--token", ghp}, Env: map[string]string{"FOO": "sk-ant-api03-abcdefghijklmnopqrstuvwxyz"}},
		{Name: "rem", Origin: Origin{File: ".mcp.json", Key: "rem"}, Type: "http", URL: "https://u:pw-literal-123456789@x.example/mcp",
			Headers: map[string]string{"Authorization": "Bearer " + ghp}},
	}
	var ts []Translated
	for _, s := range extra {
		ts = append(ts, Translate(s))
	}
	m := Merge(ts, Defaults{})
	in.Servers = append(in.Servers, m.Servers...)
	d, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	all := [][]byte{d.Team, d.Local}
	for _, b := range d.Files {
		all = append(all, b)
	}
	for _, lit := range []string{ghp, "sk-ant-api03-abcdefghijklmnopqrstuvwxyz", "pw-literal-123456789", "nk-literal-value-123", "ghp_aaaaaaaa"} {
		for _, b := range all {
			if bytes.Contains(b, []byte(lit)) {
				t.Errorf("draft contains %s:\n%s", lit, b)
			}
		}
	}
}

func TestBuildPersonalCopy(t *testing.T) {
	in := pipeline(t)
	in.Personal = []PersonalFile{{Path: "~/.claude/CLAUDE.md", Kind: "instructions", Agent: "claude-code"},
		{Path: "~/.claude/skills/review", Kind: "skill", Agent: "claude-code"}}
	in.Copy = map[string][]byte{"~/.claude/CLAUDE.md": []byte("# rules\n"), "~/.claude/skills/review/SKILL.md": []byte("---\nname: review\n---\n")}
	d, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if string(d.Files["harness/local/claude-code/CLAUDE.md"]) != "# rules\n" || d.Files["harness/local/claude-code/skills/review/SKILL.md"] == nil {
		t.Fatalf("files: %v", keysOf(d.Files))
	}
	l := string(d.Local)
	if !strings.Contains(l, "./harness/local/claude-code/CLAUDE.md") || !strings.Contains(l, "./harness/local/claude-code/skills/review") {
		t.Fatalf("local:\n%s", l)
	}
	if _, vs, err := policy.Resolve(func() fstest.MapFS {
		f := draftFS(d)
		f["harness/tools/tools-mcp"] = &fstest.MapFile{Data: []byte("#!/bin/sh\n")}
		return f
	}()); err != nil || len(vs) != 0 {
		t.Fatalf("resolve: %v %+v", err, vs)
	}
}

func keysOf[V any](m map[string]V) []string { return sortedKeys(m) }
