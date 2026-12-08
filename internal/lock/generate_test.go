package lock

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// fixture copies internal/render/testdata/in/full into a mutable MapFS.
func fixture(t *testing.T) fstest.MapFS {
	t.Helper()
	root := filepath.Join("..", "render", "testdata", "in", "full")
	m := fstest.MapFS{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(root, p)
		m[filepath.ToSlash(rel)] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func resolved(t *testing.T, fsys fs.FS) *spec.Resolved {
	t.Helper()
	team, err := spec.Load(fsys, "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var local *spec.LoadResult
	if _, err := fs.Stat(fsys, "harness.local.yaml"); err == nil {
		if local, err = spec.Load(fsys, "harness.local.yaml"); err != nil {
			t.Fatal(err)
		}
	}
	r, vs := spec.Merge(team, local)
	if len(vs) != 0 {
		t.Fatal(vs)
	}
	return r
}

func gen(t *testing.T, fsys fs.FS, f *fakes, prev *Lock, upgrade bool) *Lock {
	t.Helper()
	l, _, err := Generate(resolved(t, fsys), fsys, prev, f.resolvers(), Options{Upgrade: upgrade, HacVersion: "v0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestGenerateFull(t *testing.T) {
	f := newFakes()
	l := gen(t, fixture(t), f, nil, false)
	if l.LockVersion != 1 || l.Hac != "v0.1.0" {
		t.Fatalf("header %+v", l)
	}
	if l.Agents["claude-code"].Version != "2.3.0" || l.Agents["codex"].Version != "0.9.1" || l.Agents["codex"].Package != "@openai/codex" {
		t.Fatalf("agents %+v", l.Agents)
	}
	if g := l.Images["mcp:github"]; g.Digest != "sha256:"+strings.Repeat("0", 64) || f.calls["digest"] != 0 {
		t.Fatalf("github %+v calls %d", g, f.calls["digest"])
	}
	if l.Images["runtime"].Dockerfile == "" || l.Images["runtime"].Digest != "" {
		t.Fatalf("runtime %+v", l.Images["runtime"])
	}
	if s := l.Skills["git+https://github.com/acme/team-skills@v1.4"]; s.Commit != hex64[:40] || s.SHA256 == "" {
		t.Fatalf("skills %+v", l.Skills)
	}
	for _, p := range []string{"harness/tools/pg-mcp", "harness/hooks/block-dangerous.sh", "harness/skills/review"} {
		if l.Files[p] == "" {
			t.Errorf("no file hash for %s: %v", p, l.Files)
		}
	}
	if vs := l.Check(); len(vs) != 0 {
		t.Fatalf("generated lock invalid: %v", vs)
	}
}

func TestGenerateIdempotent(t *testing.T) {
	fsys := fixture(t)
	f := newFakes()
	first := gen(t, fsys, f, nil, false)
	f.versions["@openai/codex"] = append(f.versions["@openai/codex"], "0.9.9")
	f.calls = map[string]int{}
	second := gen(t, fsys, f, first, false)
	if !bytes.Equal(first.Marshal(), second.Marshal()) {
		t.Fatalf("not idempotent:\n%s\n%s", first.Marshal(), second.Marshal())
	}
	if f.calls["git"] != 0 {
		t.Fatalf("git called %d times without upgrade", f.calls["git"])
	}
}

func TestGenerateUpgrade(t *testing.T) {
	fsys := fixture(t)
	f := newFakes()
	first := gen(t, fsys, f, nil, false)
	f.versions["@openai/codex"] = append(f.versions["@openai/codex"], "0.9.9")
	if got := gen(t, fsys, f, first, true).Agents["codex"].Version; got != "0.9.9" {
		t.Fatalf("upgrade -> %s", got)
	}
}

func TestGenerateTagImage(t *testing.T) {
	fsys := fixture(t)
	fsys["harness.yaml"].Data = bytes.Replace(fsys["harness.yaml"].Data,
		[]byte("ghcr.io/github/github-mcp-server@sha256:"+strings.Repeat("0", 64)), []byte("ghcr.io/x:1.2"), 1)
	f := newFakes()
	l := gen(t, fsys, f, nil, false)
	if l.Images["mcp:github"].Digest != "sha256:"+hex64 || f.calls["digest"] != 1 {
		t.Fatalf("%+v calls %d", l.Images["mcp:github"], f.calls["digest"])
	}
	f.calls = map[string]int{}
	gen(t, fsys, f, l, false)
	if f.calls["digest"] != 0 {
		t.Fatal("digest re-resolved without upgrade")
	}
}

func TestGenerateRuntimeDigestReset(t *testing.T) {
	fsys := fixture(t)
	f := newFakes()
	l := gen(t, fsys, f, nil, false)
	rt := l.Images["runtime"]
	rt.Digest = "sha256:" + hex64 // as if CI built it
	l.Images["runtime"] = rt
	if gen(t, fsys, f, l, false).Images["runtime"].Digest != rt.Digest {
		t.Fatal("unchanged Dockerfile lost the digest")
	}
	fsys["harness/Dockerfile"] = &fstest.MapFile{Data: []byte("FROM other\n")}
	if d := gen(t, fsys, f, l, false).Images["runtime"].Digest; d != "" {
		t.Fatalf("changed Dockerfile kept digest %s", d)
	}
}

func TestGenerateIgnoresLocalLayer(t *testing.T) {
	fsys := fixture(t)
	fsys["harness/tools/mine"] = &fstest.MapFile{Data: []byte("x")}
	fsys["harness.local.yaml"] = &fstest.MapFile{Data: []byte("version: 1\nmcp:\n  mine: { command: harness/tools/mine, network: [] }\n")}
	l := gen(t, fsys, newFakes(), nil, false)
	if _, ok := l.Images["mcp:mine"]; ok {
		t.Fatal("local MCP image in lock")
	}
	if _, ok := l.Files["harness/tools/mine"]; ok {
		t.Fatal("local tool in lock")
	}
}

func TestGenerateResolverError(t *testing.T) {
	f := newFakes()
	f.fail = "versions"
	fsys := fixture(t)
	_, _, err := Generate(resolved(t, fsys), fsys, nil, f.resolvers(), Options{HacVersion: "v0.1.0"})
	if err == nil || !strings.Contains(err.Error(), "@anthropic-ai/claude-code") {
		t.Fatalf("err = %v", err)
	}
}

func TestGenerateBadInlineDigest(t *testing.T) {
	fsys := fixture(t)
	fsys["harness.yaml"].Data = bytes.Replace(fsys["harness.yaml"].Data, []byte("@sha256:"+strings.Repeat("0", 64)), []byte("@sha256:1"), 1)
	_, _, err := Generate(resolved(t, fsys), fsys, nil, newFakes().resolvers(), Options{HacVersion: "v0.1.0"})
	if err == nil || !strings.Contains(err.Error(), "mcp.github") {
		t.Fatalf("err = %v", err)
	}
}

func withService(fsys fstest.MapFS) {
	fsys["harness.yaml"].Data = append(fsys["harness.yaml"].Data, []byte("services:\n  db: { image: \"postgres:16\" }\n")...)
}

func TestGenerateServiceImage(t *testing.T) {
	fsys := fixture(t)
	withService(fsys)
	f := newFakes()
	l := gen(t, fsys, f, nil, false)
	if p := l.Images["service:db"]; p.Ref != "postgres:16" || p.Digest != "sha256:"+hex64 {
		t.Fatalf("%+v", p)
	}
	f.calls = map[string]int{}
	gen(t, fsys, f, l, false)
	if f.calls["digest"] != 0 {
		t.Fatal("service digest re-resolved without upgrade")
	}
}
