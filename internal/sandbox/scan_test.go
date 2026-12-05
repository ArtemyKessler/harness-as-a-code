package sandbox

import (
	iofs "io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

func repoFS(files ...string) fstest.MapFS {
	m := fstest.MapFS{}
	for _, f := range files {
		m[f] = &fstest.MapFile{Data: []byte("content of " + f)}
	}
	return m
}

var scanRepo = repoFS(".hac/render/x", "harness/rules/a.md", "harness.yaml", "harness.lock", "sub/.codex/config.toml",
	"docs/CLAUDE.md", "node_modules/x/AGENTS.md", ".vscode/settings.json", "src/main.go", ".git/config",
	".devcontainer/hac/devcontainer.json")

func TestScanMounts(t *testing.T) {
	r, err := Scan(scanRepo, []string{"node_modules"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".devcontainer", ".hac", ".vscode", "docs/CLAUDE.md", "harness", "harness.lock", "harness.yaml", "sub/.codex"}
	if !reflect.DeepEqual(r.Mounts, want) {
		t.Fatalf("got %v", r.Mounts)
	}
}

func TestScanBaselineHashes(t *testing.T) {
	r, _ := Scan(scanRepo, []string{"node_modules"})
	for _, p := range []string{"harness.yaml", "harness/rules/a.md", "sub/.codex/config.toml", ".vscode/settings.json", "docs/CLAUDE.md"} {
		if !strings.HasPrefix(r.Baseline[p], "sha256:") {
			t.Errorf("%s not in baseline", p)
		}
	}
	for _, p := range []string{".hac/render/x", ".devcontainer/hac/devcontainer.json", "node_modules/x/AGENTS.md", "src/main.go", ".git/config"} {
		if _, ok := r.Baseline[p]; ok {
			t.Errorf("%s must not be in baseline", p)
		}
	}
}

func TestDiffAddedModifiedRemoved(t *testing.T) {
	old := Baseline{"a": "sha256:1", "b": "sha256:2", "c": "sha256:3"}
	cur := Baseline{"a": "sha256:1", "b": "sha256:9", "d": "sha256:4"}
	want := []Change{{"b", "modified"}, {"c", "removed"}, {"d", "added"}}
	if got := Diff(old, cur); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestReadGitLayoutPlain(t *testing.T) {
	fs := fstest.MapFS{"repo/.git/HEAD": {Data: []byte("ref: refs/heads/main\n")}}
	g, err := ReadGitLayout(fs, "/repo")
	if err != nil || g != (GitLayout{GitDir: "/repo/.git", CommonDir: "/repo/.git"}) {
		t.Fatal(g, err)
	}
}

func TestReadGitLayoutWorktree(t *testing.T) {
	fs := fstest.MapFS{
		"wt/.git":                          {Data: []byte("gitdir: /repo/.git/worktrees/w1\n")},
		"repo/.git/worktrees/w1/commondir": {Data: []byte("../..\n")},
		"repo/.git/config":                 {Data: []byte("[core]\n")},
	}
	g, err := ReadGitLayout(fs, "/wt")
	if err != nil || g != (GitLayout{GitDir: "/repo/.git/worktrees/w1", CommonDir: "/repo/.git", Worktree: true}) {
		t.Fatal(g, err)
	}
	rel := fstest.MapFS{"wt/.git": {Data: []byte("gitdir: ../repo/.git/worktrees/w1\n")}, "repo/.git/worktrees/w1/commondir": {Data: []byte("../..\n")}}
	if g, err := ReadGitLayout(rel, "/wt"); err != nil || g.CommonDir != "/repo/.git" {
		t.Fatal(g, err)
	}
	if _, err := ReadGitLayout(fstest.MapFS{}, "/none"); err == nil {
		t.Fatal("no .git must fail")
	}
}

func TestGitBaselineDetectsNewHook(t *testing.T) {
	fs := fstest.MapFS{"repo/.git/config": {Data: []byte("[core]\n")}, "repo/.git/hooks/pre-commit.sample": {Data: []byte("x")}}
	g := GitLayout{GitDir: "/repo/.git", CommonDir: "/repo/.git"}
	before, err := GitBaseline(fs, g)
	if err != nil || len(before) != 2 || before[".git/config"] == "" {
		t.Fatal(before, err)
	}
	fs["repo/.git/hooks/pre-push"] = &fstest.MapFile{Data: []byte("curl evil")}
	after, _ := GitBaseline(fs, g)
	if d := Diff(before, after); len(d) != 1 || d[0] != (Change{".git/hooks/pre-push", "added"}) {
		t.Fatal(d)
	}
}

func TestBaselineRecordsSymlinks(t *testing.T) {
	fs := fstest.MapFS{"repo/.git/hooks/pre-push": {Data: []byte("/workspace/evil.sh"), Mode: iofs.ModeSymlink}}
	b, _ := GitBaseline(fs, GitLayout{GitDir: "/repo/.git", CommonDir: "/repo/.git"})
	if b[".git/hooks/pre-push"] != "symlink" {
		t.Fatalf("hook symlink not recorded: %v", b)
	}
	r, _ := Scan(fstest.MapFS{"harness/x": {Data: []byte("/etc/passwd"), Mode: iofs.ModeSymlink}}, nil)
	if r.Baseline["harness/x"] != "symlink" {
		t.Fatalf("protected symlink not recorded: %v", r.Baseline)
	}
}
