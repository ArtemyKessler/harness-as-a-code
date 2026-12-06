package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
)

// agentClone is the agent's clone of the sbx repository; the fake docker answers
// "git -C /workspace …" in the sandbox by running git in it.
type agentClone struct {
	t   *testing.T
	dir string
}

func newAgentClone(t *testing.T, s *sbx) *agentClone {
	t.Helper()
	c := &agentClone{t: t, dir: filepath.Join(t.TempDir(), "clone")}
	if out, err := exec.Command("git", "clone", "-q", "--origin", "host", s.dir, c.dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	s.dock.runIO = func(cmd string, st docker.IO) (bool, error) {
		i := strings.Index(cmd, " git -C /workspace ")
		if i < 0 {
			return false, nil
		}
		g := exec.Command("git", append([]string{"-C", c.dir}, strings.Fields(cmd[i+len(" git -C /workspace "):])...)...)
		g.Stdout, g.Stderr = st.Stdout, st.Stderr
		return true, g.Run()
	}
	s.dock.out = func(cmd string) ([]byte, bool, error) {
		i := strings.Index(cmd, " git -C /workspace ")
		if i < 0 {
			return nil, false, nil
		}
		out, err := exec.Command("git", append([]string{"-C", c.dir}, strings.Fields(cmd[i+len(" git -C /workspace "):])...)...).Output()
		return out, true, err
	}
	return c
}

func (c *agentClone) git(args ...string) string {
	c.t.Helper()
	g := exec.Command("git", append([]string{"-C", c.dir, "-c", "user.name=Agent", "-c", "user.email=a@x"}, args...)...)
	out, err := g.CombinedOutput()
	if err != nil {
		c.t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (c *agentClone) commit(file string) string {
	c.t.Helper()
	os.WriteFile(filepath.Join(c.dir, file), []byte(file+"\n"), 0o644)
	c.git("add", "-A")
	c.git("commit", "-q", "-m", "agent "+file)
	return c.git("rev-parse", "HEAD")
}

func refs(t *testing.T, dir, prefix string) string {
	t.Helper()
	return strings.TrimSpace(gitOut(t, dir, "for-each-ref", "--format=%(refname) %(objectname)", prefix))
}

func TestFetchCreatesAgentRefs(t *testing.T) {
	s := upped(t)
	c := newAgentClone(t, s)
	c.git("switch", "-q", "-c", "feature")
	feat := c.commit("f.txt")
	headBefore := gitOut(t, s.dir, "rev-parse", "HEAD")
	statusBefore := gitOut(t, s.dir, "status", "--porcelain")
	code, out, e := s.run("fetch")
	if code != 0 {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	r := refs(t, s.dir, "refs/remotes/agent/")
	if !strings.Contains(r, "refs/remotes/agent/feature "+feat) || !strings.Contains(r, "refs/remotes/agent/main ") {
		t.Fatalf("refs: %s", r)
	}
	if gitOut(t, s.dir, "rev-parse", "HEAD") != headBefore || gitOut(t, s.dir, "status", "--porcelain") != statusBefore {
		t.Fatal("fetch changed the host working copy")
	}
	if !strings.Contains(out, "agent/feature: new branch") {
		t.Fatalf("summary: %s", out)
	}
	logb, _ := os.ReadFile(filepath.Join(s.dir, ".hac", "logs", "host.jsonl"))
	if !strings.Contains(string(logb), `"agent.fetch"`) {
		t.Fatalf("no agent.fetch event: %s", logb)
	}
}

func TestFetchSummary(t *testing.T) {
	s := upped(t)
	c := newAgentClone(t, s)
	c.git("switch", "-q", "-c", "feature")
	c.commit("f.txt")
	c.git("branch", "old")
	if code, _, e := s.run("fetch"); code != 0 {
		t.Fatal(e)
	}
	c.commit("g.txt")
	c.git("branch", "-D", "old")
	code, out, e := s.run("fetch")
	if code != 0 || !strings.Contains(out, "agent/feature: 1 new commits") || !strings.Contains(out, "agent/old: deleted") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if strings.Contains(refs(t, s.dir, "refs/remotes/agent/"), "agent/old") {
		t.Fatal("deleted branch not pruned")
	}
}

func TestFetchWorktreeNamespace(t *testing.T) {
	s := upped(t)
	c := newAgentClone(t, s)
	if code, _, e := s.run("fetch"); code != 0 {
		t.Fatal(e)
	}
	mainRefs := refs(t, s.dir, "refs/remotes/agent/")
	wt := filepath.Join(filepath.Dir(s.absDir()), "wt-a")
	s.git(t, "worktree", "add", "-q", "-b", "wt", wt)
	c.git("switch", "-q", "-c", "only-wt")
	c.git("branch", "-D", "main")
	s.dir = wt
	if code, out, e := s.run("fetch"); code != 0 {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if r := refs(t, wt, "refs/remotes/agent-wt-a/"); !strings.Contains(r, "refs/remotes/agent-wt-a/only-wt ") {
		t.Fatalf("worktree refs: %s", r)
	}
	if refs(t, wt, "refs/remotes/agent/") != mainRefs {
		t.Fatal("worktree fetch touched refs/remotes/agent/*")
	}
}

func TestFetchEmpty(t *testing.T) {
	s := upped(t)
	c := newAgentClone(t, s)
	c.git("checkout", "-q", "--detach")
	c.git("branch", "-D", "main")
	code, out, e := s.run("fetch")
	if code != 0 || !strings.Contains(out, "no agent branches") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
}

func TestFetchBundleTooLarge(t *testing.T) {
	s := upped(t)
	newAgentClone(t, s)
	old := maxBundleBytes
	maxBundleBytes = 64
	defer func() { maxBundleBytes = old }()
	code, out, e := s.run("fetch")
	if code != 1 || !strings.Contains(out+e, "agent bundle larger than") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if refs(t, s.dir, "refs/remotes/agent/") != "" {
		t.Fatal("refs written")
	}
}

func TestFetchRejectsCorruptBundle(t *testing.T) {
	s := upped(t)
	newAgentClone(t, s)
	s.dock.runIO = func(cmd string, st docker.IO) (bool, error) {
		if !strings.Contains(cmd, " bundle create ") {
			return false, nil
		}
		st.Stdout.Write([]byte("# v2 git bundle\n" + strings.Repeat("0", 40) + " refs/heads/main\n\nPACKgarbage"))
		return true, nil
	}
	code, out, e := s.run("fetch")
	if code != 1 {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if refs(t, s.dir, "refs/remotes/agent/") != "" {
		t.Fatal("refs written from a corrupt bundle")
	}
}

func TestRunFetchesAfterSession(t *testing.T) {
	s := upped(t)
	c := newAgentClone(t, s)
	feat := c.commit("x.txt")
	if code, out, e := s.run("run", "codex"); code != 0 {
		t.Fatalf("%s %s", out, e)
	}
	ex, bundle := -1, -1
	for i, cmd := range s.dock.calls {
		if strings.Contains(cmd, " agent codex") {
			ex = i
		}
		if strings.Contains(cmd, " bundle create ") {
			bundle = i
		}
	}
	if ex < 0 || bundle < ex {
		t.Fatalf("no fetch after the session: %v", s.dock.calls)
	}
	if !strings.Contains(refs(t, s.dir, "refs/remotes/agent/"), feat) {
		t.Fatal("agent commit not fetched")
	}
}

func TestDownVolumesRefusesUnsavedWork(t *testing.T) {
	cases := map[string]func(c *agentClone){
		"uncommitted": func(c *agentClone) { os.WriteFile(filepath.Join(c.dir, "wip.txt"), []byte("x"), 0o644) },
		"stash": func(c *agentClone) {
			os.WriteFile(filepath.Join(c.dir, "harness.yaml"), []byte("changed"), 0o644)
			c.git("stash", "-q")
		},
		"detached": func(c *agentClone) {
			c.git("checkout", "-q", "--detach")
			c.commit("lost.txt")
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			s := upped(t)
			c := newAgentClone(t, s)
			setup(c)
			code, out, e := s.run("down", "--volumes")
			if code != 1 || s.dock.called("down --volumes") {
				t.Fatalf("code %d: %s %s\n%v", code, out, e, s.dock.calls)
			}
			if code, out, e := s.run("down", "--volumes", "--force"); code != 0 || !s.dock.called("down --volumes") {
				t.Fatalf("--force: code %d: %s %s", code, out, e)
			}
		})
	}
	s := upped(t)
	newAgentClone(t, s)
	if code, out, e := s.run("down", "--volumes"); code != 0 || !s.dock.called("down --volumes") {
		t.Fatalf("clean clone: code %d: %s %s", code, out, e)
	}
}

// Dependency volumes go away with --volumes anyway: their content is not the agent's work.
func TestDownVolumesIgnoresDependencyVolumes(t *testing.T) {
	s := upped(t)
	c := newAgentClone(t, s)
	os.MkdirAll(filepath.Join(c.dir, "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(c.dir, "node_modules", "x", "i.js"), []byte("x"), 0o644)
	if code, out, e := s.run("down", "--volumes"); code != 0 || !s.dock.called("down --volumes") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
}
