package sandbox

import (
	iofs "io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
	if err != nil || g != (GitLayout{DotGit: "/repo/.git", GitDir: "/repo/.git", CommonDir: "/repo/.git"}) {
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
	if err != nil || g != (GitLayout{DotGit: "/wt/.git", GitDir: "/repo/.git/worktrees/w1", CommonDir: "/repo/.git", Worktree: true,
		InGitDir: "/repo/.git/worktrees/w1", InCommonDir: "/repo/.git"}) {
		t.Fatal(g, err)
	}
	// review I4: a relative link (worktree.useRelativePaths) resolves from /workspace in the container
	rel := fstest.MapFS{"home/u/wt/.git": {Data: []byte("gitdir: ../repo/.git/worktrees/w1\n")}, "home/u/repo/.git/worktrees/w1/commondir": {Data: []byte("../..\n")}}
	g, err = ReadGitLayout(rel, "/home/u/wt")
	if err != nil || g.CommonDir != "/home/u/repo/.git" || g.GitDir != "/home/u/repo/.git/worktrees/w1" ||
		g.InCommonDir != "/repo/.git" || g.InGitDir != "/repo/.git/worktrees/w1" {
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
	if r.Baseline["harness/x"] != "symlink:/etc/passwd" {
		t.Fatalf("protected symlink not recorded: %v", r.Baseline)
	}
}

// Review I1: CLAUDE.md -> AGENTS.md is the common layout. The link and what it points at are
// harness: both are mounted read-only and recorded, so retargeting or editing the target is drift.
func TestScanSymlinkedHarness(t *testing.T) {
	fsys := fstest.MapFS{
		"AGENTS.md":     {Data: []byte("rules")},
		"CLAUDE.md":     {Data: []byte("AGENTS.md"), Mode: iofs.ModeSymlink},
		"docs/agent.md": {Data: []byte("more rules")},
		"sub/CLAUDE.md": {Data: []byte("../docs/agent.md"), Mode: iofs.ModeSymlink},
		"x/AGENTS.md":   {Data: []byte("/etc/passwd"), Mode: iofs.ModeSymlink},
	}
	r, err := Scan(fsys, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"AGENTS.md", "CLAUDE.md", "docs/agent.md", "sub/CLAUDE.md"} {
		if !slices.Contains(r.Mounts, m) {
			t.Errorf("%s not mounted: %v", m, r.Mounts)
		}
	}
	if slices.Contains(r.Mounts, "x/AGENTS.md") {
		t.Error("a link out of the repository is mounted (it would expose a host file)")
	}
	if r.Baseline["sub/CLAUDE.md"] != "symlink:../docs/agent.md" || !strings.HasPrefix(r.Baseline["docs/agent.md"], "sha256:") {
		t.Errorf("baseline %v", r.Baseline)
	}
	fsys["docs/agent.md"] = &fstest.MapFile{Data: []byte("edited by the agent")}
	r2, _ := Scan(fsys, nil)
	if d := Diff(r.Baseline, r2.Baseline); len(d) != 1 || d[0].Path != "docs/agent.md" {
		t.Errorf("editing a link target is not drift: %v", d)
	}
}

func TestScanDirFSReadsLinks(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("rules"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("AGENTS.md", filepath.Join(dir, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	r, err := Scan(DirFS(dir), nil)
	if err != nil || r.Baseline["CLAUDE.md"] != "symlink:AGENTS.md" || !slices.Contains(r.Mounts, "CLAUDE.md") {
		t.Fatalf("%v %v %v", err, r.Baseline, r.Mounts)
	}
}

// Review C1: the files that redirect git to another config are harness too.
func TestGitBaselineLinks(t *testing.T) {
	plain := fstest.MapFS{"repo/.git/config": {Data: []byte("[core]\n")}, "repo/.git/commondir": {Data: []byte("evil\n")}}
	b, _ := GitBaseline(plain, GitLayout{DotGit: "/repo/.git", GitDir: "/repo/.git", CommonDir: "/repo/.git"})
	if !strings.HasPrefix(b[".git/commondir"], "sha256:") {
		t.Errorf("planted commondir not recorded: %v", b)
	}
	wt := fstest.MapFS{"wt/.git": {Data: []byte("gitdir: /repo/.git/worktrees/w1\n")},
		"repo/.git/worktrees/w1/commondir": {Data: []byte("../..\n")}, "repo/.git/worktrees/w1/gitdir": {Data: []byte("/wt/.git\n")}}
	g, _ := ReadGitLayout(wt, "/wt")
	b, _ = GitBaseline(wt, g)
	for _, k := range []string{".git", ".git/worktree/commondir", ".git/worktree/gitdir"} {
		if !strings.HasPrefix(b[k], "sha256:") {
			t.Errorf("%s not recorded: %v", k, b)
		}
	}
}

// Final review C1: in a worktree, a commondir planted in the (writable) common dir
// redirects host git in the main working copy, so it is recorded too.
func TestGitBaselineWorktreeCommonCommondir(t *testing.T) {
	wt := fstest.MapFS{"wt/.git": {Data: []byte("gitdir: /repo/.git/worktrees/w1\n")},
		"repo/.git/worktrees/w1/commondir": {Data: []byte("../..\n")}, "repo/.git/commondir": {Data: []byte("/evil\n")}}
	g, _ := ReadGitLayout(wt, "/wt")
	b, _ := GitBaseline(wt, g)
	if !strings.HasPrefix(b[".git/common/commondir"], "sha256:") {
		t.Errorf("commondir in the common dir not recorded: %v", b)
	}
}
