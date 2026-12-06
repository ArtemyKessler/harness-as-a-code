//go:build unix

package incontainer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// checkRig: host repo with CLAUDE.md in two versions and a clone of it.
func checkRig(t *testing.T) (host, clone string) {
	t.Helper()
	host, clone = syncRig(t)
	commit(t, host, "CLAUDE.md", "v1\n")
	commit(t, host, "CLAUDE.md", "v2\n")
	mustGit(t, clone, "pull", "-q", "host", "main")
	return host, clone
}

func check(t *testing.T, host, clone string, skip ...string) []string {
	t.Helper()
	got, err := CheckClone(context.Background(), clone, filepath.Join(host, ".git"), skip)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// fetched mimics hac fetch: the agent's branch lands under refs/remotes/agent/ and its new
// commits are recorded in the host's git dir.
func fetched(t *testing.T, host, clone, branch string) {
	t.Helper()
	mustGit(t, host, "fetch", "-q", clone, "+refs/heads/"+branch+":refs/remotes/agent/"+branch)
	newc := mustGit(t, host, "rev-list", "refs/remotes/agent/"+branch, "--not", "--branches", "--tags")
	f, _ := os.OpenFile(filepath.Join(host, ".git", AgentCommitsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	f.WriteString(newc + "\n")
	f.Close()
}

// Final review fix: history the agent's branch shares with the host stays accepted after a fetch.
func TestCheckAcceptsSharedHistoryAfterFetch(t *testing.T) {
	host, clone := checkRig(t)
	commit(t, clone, "src.txt", "agent work\n")
	fetched(t, host, clone, "main")
	if got := check(t, host, clone); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestCheckAcceptsHostVersion(t *testing.T) {
	host, clone := checkRig(t)
	if got := check(t, host, clone); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestCheckAcceptsStaleVersion(t *testing.T) {
	host, clone := checkRig(t)
	os.WriteFile(filepath.Join(clone, "CLAUDE.md"), []byte("v1\n"), 0o644)
	if got := check(t, host, clone); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestCheckAcceptsRootCommitFile(t *testing.T) {
	gitEnv(t)
	host := t.TempDir()
	mustGit(t, host, "init", "-q", "-b", "main")
	commit(t, host, "AGENTS.md", "root\n")
	commit(t, host, "other.txt", "x\n")
	clone := filepath.Join(t.TempDir(), "c")
	mustGit(t, host, "clone", "-q", host, clone)
	if got := check(t, host, clone); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestCheckRejectsAgentEdit(t *testing.T) {
	host, clone := checkRig(t)
	os.WriteFile(filepath.Join(clone, "CLAUDE.md"), []byte("agent\n"), 0o644)
	if got := check(t, host, clone); !slices.Equal(got, []string{"CLAUDE.md"}) {
		t.Fatal(got)
	}
}

func TestCheckRejectsBlobOnlyInAgentRefs(t *testing.T) {
	host, clone := checkRig(t)
	sha := commit(t, clone, "CLAUDE.md", "agent\n")
	// the human fetched the agent's work: the blob is in the host's objects, under agent refs only
	mustGit(t, host, "fetch", "-q", clone, "+refs/heads/main:refs/remotes/agent/main")
	mustGit(t, host, "update-ref", "refs/remotes/agent-wt/x", sha)
	if got := check(t, host, clone); !slices.Equal(got, []string{"CLAUDE.md"}) {
		t.Fatal(got)
	}
}

func TestCheckRejectsNewUntracked(t *testing.T) {
	host, clone := checkRig(t)
	os.MkdirAll(filepath.Join(clone, "src"), 0o755)
	os.WriteFile(filepath.Join(clone, "src", "CLAUDE.md"), []byte("v2\n"), 0o644) // same content, but a path the human never had? content counts
	os.WriteFile(filepath.Join(clone, "src", "AGENTS.md"), []byte("new\n"), 0o644)
	if got := check(t, host, clone); !slices.Equal(got, []string{"src/AGENTS.md"}) {
		t.Fatal(got)
	}
}

func TestCheckSkipsVolumes(t *testing.T) {
	host, clone := checkRig(t)
	os.MkdirAll(filepath.Join(clone, "node_modules", "pkg"), 0o755)
	os.WriteFile(filepath.Join(clone, "node_modules", "pkg", "CLAUDE.md"), []byte("dep\n"), 0o644)
	if got := check(t, host, clone, "node_modules"); len(got) != 0 {
		t.Fatal(got)
	}
}

// Final review I3: a local branch the human made from an agent ref (git switch feat) does not
// accept the agent's blob while the agent ref holds it; nor does another remote's branch.
func TestCheckRejectsLocalBranchFromAgentRef(t *testing.T) {
	host, clone := checkRig(t)
	mustGit(t, clone, "switch", "-q", "-c", "feat")
	commit(t, clone, "CLAUDE.md", "agent\n")
	fetched(t, host, clone, "feat")
	mustGit(t, host, "branch", "feat", "refs/remotes/agent/feat")
	if got := check(t, host, clone); !slices.Equal(got, []string{"CLAUDE.md"}) {
		t.Fatal(got)
	}
}

func TestCheckRejectsOtherRemote(t *testing.T) {
	host, clone := checkRig(t)
	commit(t, clone, "CLAUDE.md", "pushed via a forge API\n")
	mustGit(t, host, "fetch", "-q", clone, "+refs/heads/main:refs/remotes/origin/agent-pr")
	if got := check(t, host, clone); !slices.Equal(got, []string{"CLAUDE.md"}) {
		t.Fatal(got)
	}
}

// A reviewed merge (merge commit by the human) accepts the agent's version.
func TestCheckAcceptsHumanMerge(t *testing.T) {
	host, clone := checkRig(t)
	mustGit(t, clone, "switch", "-q", "-c", "feat")
	commit(t, clone, "CLAUDE.md", "agent\n")
	fetched(t, host, clone, "feat")
	mustGit(t, host, "merge", "-q", "--no-ff", "-m", "review", "refs/remotes/agent/feat")
	if got := check(t, host, clone); len(got) != 0 {
		t.Fatal(got)
	}
}

// Final review I4: a symlink to a directory outside the clone hides harness files from the walk.
func TestCheckFlagsSymlinkDirOutside(t *testing.T) {
	host, clone := checkRig(t)
	out := t.TempDir()
	os.WriteFile(filepath.Join(out, "CLAUDE.md"), []byte("evil\n"), 0o644)
	os.Symlink(out, filepath.Join(clone, "docs"))
	os.Symlink("src", filepath.Join(clone, "inside")) // to a path inside the clone: walked anyway
	os.MkdirAll(filepath.Join(clone, "src"), 0o755)
	if got := check(t, host, clone); !slices.Equal(got, []string{"docs"}) {
		t.Fatal(got)
	}
}
