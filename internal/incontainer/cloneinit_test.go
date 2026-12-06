//go:build unix

package incontainer

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// hostRepo is a host working copy on branch main with one commit; it returns the
// working copy, its .git (what hac mounts at /host-repo) and an empty clone dir.
func hostRepo(t *testing.T) (wc, gitDir, dir string) {
	t.Helper()
	gitEnv(t)
	wc = t.TempDir()
	mustGit(t, wc, "init", "-q", "-b", "main")
	commit(t, wc, "a.txt", "1\n")
	dir = filepath.Join(t.TempDir(), "workspace")
	os.MkdirAll(dir, 0o755)
	return wc, filepath.Join(wc, ".git"), dir
}

func TestCloneInitBranchAndUpstream(t *testing.T) {
	wc, gd, dir := hostRepo(t)
	mustGit(t, wc, "switch", "-q", "-c", "feature")
	sha := commit(t, wc, "f.txt", "f\n")
	os.MkdirAll(filepath.Join(dir, "node_modules"), 0o755) // a dependency volume
	err := CloneInit(context.Background(), CloneOptions{Dir: dir, HostRepo: gd, Branch: "feature", Commit: sha, Stdout: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	if b := mustGit(t, dir, "symbolic-ref", "--short", "HEAD"); b != "feature" {
		t.Fatalf("branch %q", b)
	}
	if u := mustGit(t, dir, "rev-parse", "--abbrev-ref", "@{upstream}"); u != "host/feature" {
		t.Fatalf("upstream %q", u)
	}
	if v := mustGit(t, dir, "config", "core.autocrlf"); v != "false" {
		t.Fatalf("autocrlf %q", v)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "f.txt")); string(b) != "f\n" {
		t.Fatalf("checkout: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, ".hac-clone")); !os.IsNotExist(err) {
		t.Fatal("temporary clone dir left behind")
	}
}

func TestCloneInitDetached(t *testing.T) {
	wc, gd, dir := hostRepo(t)
	sha := mustGit(t, wc, "rev-parse", "HEAD")
	if err := CloneInit(context.Background(), CloneOptions{Dir: dir, HostRepo: gd, Commit: sha, Stdout: &bytes.Buffer{}}); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", dir, "symbolic-ref", "-q", "HEAD").CombinedOutput(); err == nil {
		t.Fatalf("not detached: %s", out)
	}
	if h := mustGit(t, dir, "rev-parse", "HEAD"); h != sha {
		t.Fatalf("HEAD %s", h)
	}
}

func TestCloneInitIdempotent(t *testing.T) {
	wc, gd, dir := hostRepo(t)
	sha := mustGit(t, wc, "rev-parse", "HEAD")
	o := CloneOptions{Dir: dir, HostRepo: gd, Branch: "main", Commit: sha, Stdout: &bytes.Buffer{}}
	if err := CloneInit(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	mine := commit(t, dir, "mine.txt", "m\n")
	os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("wip"), 0o644)
	if err := CloneInit(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if h := mustGit(t, dir, "rev-parse", "HEAD"); h != mine {
		t.Fatal("HEAD moved")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "wip.txt")); string(b) != "wip" {
		t.Fatal("uncommitted file lost")
	}
}

func TestCloneInitSeed(t *testing.T) {
	wc, gd, dir := hostRepo(t)
	sha := mustGit(t, wc, "rev-parse", "HEAD")
	seed := t.TempDir()
	os.WriteFile(filepath.Join(seed, ".env.example"), []byte("A=1\n"), 0o644)
	os.MkdirAll(filepath.Join(seed, "tools"), 0o755)
	os.WriteFile(filepath.Join(seed, "tools", "run.sh"), []byte("#!/bin/sh\n"), 0o755)
	var out bytes.Buffer
	o := CloneOptions{Dir: dir, HostRepo: gd, Branch: "main", Commit: sha, SeedDir: seed, Stdout: &out,
		Seed: []SeedFile{{From: ".env.example", To: ".env"}, {From: "tools/run.sh", To: "bin/run.sh"}, {From: "missing.conf", To: "missing.conf"}}}
	if err := CloneInit(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".env")); string(b) != "A=1\n" {
		t.Fatalf(".env %q", b)
	}
	if st, err := os.Stat(filepath.Join(dir, "bin", "run.sh")); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("run.sh: %v %v", st, err)
	}
	if !strings.Contains(out.String(), "warning: seed missing.conf not found on the host") {
		t.Fatalf("out: %s", out.String())
	}
}

func TestCloneInitSeedNeverOverwrites(t *testing.T) {
	wc, gd, dir := hostRepo(t)
	sha := commit(t, wc, "config.yml", "tracked\n")
	seed := t.TempDir()
	os.WriteFile(filepath.Join(seed, "config.local.yml"), []byte("local\n"), 0o644)
	o := CloneOptions{Dir: dir, HostRepo: gd, Branch: "main", Commit: sha, SeedDir: seed, Stdout: &bytes.Buffer{},
		Seed: []SeedFile{{From: "config.local.yml", To: "config.yml"}}}
	if err := CloneInit(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "config.yml")); string(b) != "tracked\n" {
		t.Fatalf("seed overwrote a file of the clone: %q", b)
	}
}

func TestCloneInitSubmodule(t *testing.T) {
	wc, gd, dir := hostRepo(t)
	sub := t.TempDir()
	mustGit(t, sub, "init", "-q", "-b", "main")
	commit(t, sub, "lib.txt", "lib\n")
	mustGit(t, wc, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "lib")
	mustGit(t, wc, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "other")
	sha := commit(t, wc, "b.txt", "b\n")
	os.RemoveAll(filepath.Join(gd, "modules", "other")) // never checked out on the host
	os.RemoveAll(sub)                                   // no network: modules/ is the only source
	var out bytes.Buffer
	if err := CloneInit(context.Background(), CloneOptions{Dir: dir, HostRepo: gd, Branch: "main", Commit: sha, Stdout: &out}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "lib", "lib.txt")); string(b) != "lib\n" {
		t.Fatalf("submodule not checked out: %q\n%s", b, out.String())
	}
	if !strings.Contains(out.String(), "warning: submodule other left uninitialized: not checked out on the host") {
		t.Fatalf("out: %s", out.String())
	}
}

func TestCloneInitLFS(t *testing.T) {
	wc, gd, dir := hostRepo(t)
	if exec.Command("git", "lfs", "version").Run() != nil {
		t.Skip("git-lfs not installed")
	}
	mustGit(t, wc, "lfs", "install", "--local")
	mustGit(t, wc, "lfs", "track", "*.bin")
	sha := commit(t, wc, "big.bin", "real content\n")
	var out bytes.Buffer
	if err := CloneInit(context.Background(), CloneOptions{Dir: dir, HostRepo: gd, Branch: "main", Commit: sha, Stdout: &out}); err != nil {
		t.Fatalf("%v %s", err, out.String())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "big.bin")); string(b) != "real content\n" {
		t.Fatalf("LFS file: %q\n%s", b, out.String())
	}
	if s := mustGit(t, dir, "status", "--porcelain"); s != "" {
		t.Fatalf("clone dirty after LFS checkout: %s", s)
	}
	// an object the host lacks: the file stays a pointer, with a warning
	_, gd2, dir2 := hostRepo(t)
	wc2 := filepath.Dir(gd2)
	mustGit(t, wc2, "lfs", "install", "--local")
	mustGit(t, wc2, "lfs", "track", "*.bin")
	sha2 := commit(t, wc2, "big.bin", "x\n")
	os.RemoveAll(filepath.Join(gd2, "lfs", "objects"))
	out.Reset()
	if err := CloneInit(context.Background(), CloneOptions{Dir: dir2, HostRepo: gd2, Branch: "main", Commit: sha2, Stdout: &out}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "warning: LFS objects left as pointers") {
		t.Fatalf("out: %s", out.String())
	}
}

// Final review I6: a clone-init that died after moving .git into place is finished next time.
func TestCloneInitResumesIncomplete(t *testing.T) {
	wc, gd, dir := hostRepo(t)
	sha := commit(t, wc, "f.txt", "f\n")
	seed := t.TempDir()
	os.WriteFile(filepath.Join(seed, "local.conf"), []byte("x\n"), 0o644)
	o := CloneOptions{Dir: dir, HostRepo: gd, Branch: "main", Commit: sha, SeedDir: seed, Stdout: &bytes.Buffer{},
		Seed: []SeedFile{{From: "local.conf", To: "local.conf"}}}
	// the state a crash right after the rename leaves: .git without checkout or seed
	mustGit(t, t.TempDir(), "clone", "-q", "--no-checkout", "--origin", "host", gd, filepath.Join(dir, ".hac-clone"))
	os.Rename(filepath.Join(dir, ".hac-clone", ".git"), filepath.Join(dir, ".git"))
	os.RemoveAll(filepath.Join(dir, ".hac-clone"))
	if err := CloneInit(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "f.txt")); string(b) != "f\n" {
		t.Fatalf("not checked out: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "local.conf")); err != nil {
		t.Fatal("not seeded")
	}
}
