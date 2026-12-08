//go:build unix

package incontainer

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// hookRepo makes a repository whose hooks all go through the dispatcher (this test binary).
func hookRepo(t *testing.T) (repo string, env []string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo, disp := t.TempDir(), t.TempDir()
	for _, h := range GitHookNames {
		os.WriteFile(filepath.Join(disp, h), []byte("#!/bin/sh\nexec \""+os.Args[0]+"\" git-hook "+h+" \"$@\"\n"), 0o755)
	}
	env = append(os.Environ(), "HAC_TEST_GITHOOK=1", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0="+disp,
		"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com", "GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		"HAC_AGENTS=claude-code@2.1.0,codex@0.80.0", "HAC_LOCK_HASH=sha256:aa", "HAC_LOCAL_HASH=", "HAC_AGENT=")
	if out, err := git(t, repo, env, "init", "-q", "-b", "main"); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	return repo, env
}

func TestGitHookReferenceTransactionOutsideRepo(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	var errb strings.Builder
	if code := GitHook("reference-transaction", []string{"prepared"}, strings.NewReader(""), io.Discard, &errb); code != 0 {
		t.Fatalf("code %d: %s", code, errb.String())
	}
	if code := GitHook("pre-commit", nil, strings.NewReader(""), io.Discard, &errb); code == 0 {
		t.Fatal("pre-commit outside a repository must fail")
	}
}

func git(t *testing.T, dir string, env []string, args ...string) (string, error) {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir}, args...)...)
	c.Env = env
	out, err := c.CombinedOutput()
	return string(out), err
}

func lastMessage(t *testing.T, repo string, env []string) string {
	out, err := git(t, repo, env, "log", "-1", "--format=%B")
	if err != nil {
		t.Fatal(out)
	}
	return out
}

func TestGitHookAddsTrailers(t *testing.T) {
	repo, env := hookRepo(t)
	env = append(env, "HAC_AGENT=claude-code", "HAC_LOCAL_HASH=sha256:bb")
	if out, err := git(t, repo, env, "commit", "-q", "--allow-empty", "-m", "subject"); err != nil {
		t.Fatal(out)
	}
	msg := lastMessage(t, repo, env)
	for _, want := range []string{"Harness-Agent: claude-code 2.1.0", "Harness-Lock: sha256:aa", "Harness-Local: sha256:bb"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
}

func TestGitHookNoAgentNoTrailers(t *testing.T) {
	repo, env := hookRepo(t)
	if out, err := git(t, repo, env, "commit", "-q", "--allow-empty", "-m", "subject"); err != nil {
		t.Fatal(out)
	}
	if msg := lastMessage(t, repo, env); strings.Contains(msg, "Harness-") {
		t.Fatal(msg)
	}
}

func TestGitHookRunsRepoHookFirst(t *testing.T) {
	repo, env := hookRepo(t)
	env = append(env, "HAC_AGENT=claude-code")
	os.WriteFile(filepath.Join(repo, ".git", "hooks", "commit-msg"), []byte("#!/bin/sh\necho repo hook refuses >&2\nexit 1\n"), 0o755)
	out, err := git(t, repo, env, "commit", "-q", "--allow-empty", "-m", "subject")
	if err == nil || !strings.Contains(out, "repo hook refuses") {
		t.Fatalf("commit must fail: %v %s", err, out)
	}
}

func TestGitHookRespectsRepoHooksPath(t *testing.T) {
	repo, env := hookRepo(t)
	git(t, repo, env, "config", "core.hooksPath", ".husky")
	os.MkdirAll(filepath.Join(repo, ".husky"), 0o755)
	os.WriteFile(filepath.Join(repo, ".husky", "pre-commit"), []byte("#!/bin/sh\ntouch \"$(git rev-parse --show-toplevel)/.ran\"\n"), 0o755)
	if out, err := git(t, repo, env, "commit", "-q", "--allow-empty", "-m", "s"); err != nil {
		t.Fatal(out)
	}
	if _, err := os.Stat(filepath.Join(repo, ".ran")); err != nil {
		t.Fatal(".husky/pre-commit did not run")
	}
}

func TestGitHookMissingRepoHook(t *testing.T) {
	repo, env := hookRepo(t)
	c := exec.Command(os.Args[0], "git-hook", "pre-push", "origin", "url")
	c.Dir, c.Env = repo, env
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}
