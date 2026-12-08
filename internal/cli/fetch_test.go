package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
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
		i := strings.Index(cmd, " -C /workspace ")
		if i < 0 {
			return false, nil
		}
		g := exec.Command("git", append([]string{"-C", c.dir}, strings.Fields(cmd[i+len(" -C /workspace "):])...)...)
		g.Stdout, g.Stderr = st.Stdout, st.Stderr
		return true, g.Run()
	}
	s.dock.out = func(cmd string) ([]byte, bool, error) {
		i := strings.Index(cmd, " -C /workspace ")
		if i < 0 {
			return nil, false, nil
		}
		out, err := exec.Command("git", append([]string{"-C", c.dir}, strings.Fields(cmd[i+len(" -C /workspace "):])...)...).Output()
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
	// the agent's commits are recorded for the clone check; the shared base is not
	rec, _ := os.ReadFile(filepath.Join(s.dir, ".git", incontainer.AgentCommitsFile))
	if !strings.Contains(string(rec), feat) || strings.Contains(string(rec), strings.TrimSpace(headBefore)) {
		t.Fatalf("agent commits record: %q", rec)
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
	gl, _ := sandbox.ReadGitLayout(os.DirFS("/"), filepath.ToSlash(wt))
	ns := agentRefNamespace(gl, wt)
	if !strings.HasPrefix(ns, "agent-wt-a-") {
		t.Fatalf("namespace %q", ns)
	}
	if r := refs(t, wt, "refs/remotes/"+ns+"/"); !strings.Contains(r, "refs/remotes/"+ns+"/only-wt ") {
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
	c := newAgentClone(t, s)
	c.commit("big.txt")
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
	c := newAgentClone(t, s)
	c.commit("x.txt")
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

// Final review I1: objects in the bundle are fsck'd before any ref moves.
func TestFetchRejectsMalformedObject(t *testing.T) {
	s := upped(t)
	c := newAgentClone(t, s)
	tree := c.git("write-tree")
	body := fmt.Sprintf("tree %s\nparent %s\nauthor a <a@x> 1 +0000\ncommitter broken 1 +0000\n\nbad\n", tree, c.git("rev-parse", "HEAD"))
	g := exec.Command("git", "-C", c.dir, "hash-object", "-t", "commit", "-w", "--stdin", "--literally")
	g.Stdin = strings.NewReader(body)
	sha, err := g.Output()
	if err != nil {
		t.Fatal(err)
	}
	c.git("update-ref", "refs/heads/bad", strings.TrimSpace(string(sha)))
	code, out, e := s.run("fetch")
	if code != 1 || !strings.Contains(out+e, "missingEmail") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if refs(t, s.dir, "refs/remotes/agent/") != "" {
		t.Fatal("refs written from a bundle that fails fsck")
	}
}

// Final review I2: only branches come from the bundle; a tag in it is refused, never imported.
func TestFetchRefusesBundleTags(t *testing.T) {
	s := upped(t)
	c := newAgentClone(t, s)
	c.commit("x.txt")
	c.git("tag", "evil")
	s.dock.runIO = func(cmd string, st docker.IO) (bool, error) {
		if !strings.Contains(cmd, " bundle create ") {
			return false, nil
		}
		g := exec.Command("git", "-C", c.dir, "bundle", "create", "-", "--branches", "--tags")
		g.Stdout = st.Stdout
		return true, g.Run()
	}
	if code, out, e := s.run("fetch"); code != 1 || !strings.Contains(out+e, "refs/tags/evil") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if strings.TrimSpace(gitOut(t, s.dir, "tag", "-l")) != "" || refs(t, s.dir, "refs/remotes/agent/") != "" {
		t.Fatal("bundle with a tag changed host refs")
	}
}

// Final review I7: the bundle holds only what the host lacks; branches at host commits need none.
func TestFetchIncremental(t *testing.T) {
	s := upped(t)
	c := newAgentClone(t, s)
	c.git("branch", "same")
	if code, out, e := s.run("fetch"); code != 0 || !strings.Contains(out, "agent/same: new branch") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if s.dock.called(" bundle create ") {
		t.Fatal("a bundle was made although the host has every commit")
	}
	c.commit("n.txt")
	if code, out, e := s.run("fetch"); code != 0 {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if !s.dock.called(" bundle create - --branches --not --remotes=host") {
		t.Fatalf("not incremental: %v", s.dock.calls)
	}
}

// Final review I5: worktrees with the same directory name in different places do not share refs.
func TestAgentRefNamespaceDistinct(t *testing.T) {
	wt := sandbox.GitLayout{Worktree: true}
	seen := map[string]string{}
	for _, root := range []string{"/a/feat", "/b/feat", "/a/Feat", "/a/a.b", "/a/a_b", "/a/фича", "/a/задача"} {
		ns := agentRefNamespace(wt, root)
		if other, ok := seen[ns]; ok {
			t.Fatalf("%s and %s share %s", root, other, ns)
		}
		seen[ns] = root
	}
	if agentRefNamespace(sandbox.GitLayout{}, "/a/feat") != "agent" {
		t.Fatal("main working copy")
	}
}

// Final review I8: down --volumes stops the agent before it fetches and checks.
func TestDownVolumesStopsAgentFirst(t *testing.T) {
	s := upped(t)
	newAgentClone(t, s)
	if code, out, e := s.run("down", "--volumes"); code != 0 {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	stop, first := -1, -1
	for i, c := range s.dock.calls {
		if strings.HasSuffix(c, " stop agent") && stop < 0 {
			stop = i
		}
		if strings.Contains(c, " -C /workspace ") && first < 0 {
			first = i
		}
	}
	if stop < 0 || first < stop {
		t.Fatalf("agent not stopped first: %v", s.dock.calls)
	}
}

func TestFetchFlagsHookFiles(t *testing.T) {
	s := upped(t)
	gitOut(t, s.dir, "config", "core.hooksPath", "scripts/hooks")
	c := newAgentClone(t, s)
	c.git("switch", "-q", "-c", "hooks")
	os.MkdirAll(filepath.Join(c.dir, ".husky"), 0o755)
	os.MkdirAll(filepath.Join(c.dir, "scripts", "hooks"), 0o755)
	c.commit(".husky/pre-commit")
	c.commit("scripts/hooks/post-merge")
	c.commit("plain.txt")
	code, out, e := s.run("fetch")
	if code != 0 || !strings.Contains(out, "warning: agent/hooks changes harness or git hook files: .husky/pre-commit, scripts/hooks/post-merge;") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if strings.Contains(out, "plain.txt") {
		t.Fatalf("ordinary file flagged: %s", out)
	}
	// already reported commits are not flagged again
	c.commit("more.txt")
	if code, out, _ := s.run("fetch"); code != 0 || strings.Contains(out, "warning:") {
		t.Fatalf("flagged twice: %s", out)
	}
}
