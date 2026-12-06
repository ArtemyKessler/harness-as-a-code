//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hostGit(t *testing.T, args ...string) string {
	t.Helper()
	code, out, errOut := e.cmd("git", append([]string{"-C", e.repo}, args...)...)
	if code != 0 {
		t.Fatalf("host git %v: %s", args, errOut)
	}
	return strings.TrimSpace(out)
}

func agentOut(t *testing.T, script string) string {
	t.Helper()
	code, out, errOut := e.agent(script)
	if code != 0 {
		t.Fatalf("%s: %d %s", script, code, errOut)
	}
	return strings.TrimSpace(out)
}

// 19. The host's git dir is read-only, its working copy and secret files are not there.
func TestCloneIsolatesHost(t *testing.T) {
	requireUp(t)
	before := hostGit(t, "status", "--porcelain")
	for _, script := range []string{"touch /host-repo/config", "touch /host-repo/commondir", "echo x >> /host-repo/hooks/pre-push"} {
		if code, _, errOut := e.agent(script); code == 0 || !strings.Contains(errOut, "Read-only file system") {
			t.Errorf("%s: %d %q", script, code, errOut)
		}
	}
	if code, _, _ := e.agent("test -e /workspace/.env"); code == 0 {
		t.Error("the host's .env is in the agent's clone")
	}
	if code, out, _ := e.agent("grep -r " + echoToken + " /workspace /host-repo 2>/dev/null"); code == 0 {
		t.Errorf("the secret is visible to the agent: %q", out)
	}
	e.agent("echo scratch > /workspace/scratch.txt && rm /workspace/scratch.txt")
	if after := hostGit(t, "status", "--porcelain"); after != before {
		t.Errorf("host working copy changed:\n%s\n---\n%s", before, after)
	}
}

// 20. The clone follows the host's branch and commit; seed files are in place.
func TestCloneOnHostBranch(t *testing.T) {
	requireUp(t)
	if b := agentOut(t, "git symbolic-ref --short HEAD"); b != "main" {
		t.Errorf("branch %q", b)
	}
	if h, want := agentOut(t, "git rev-parse HEAD"), hostGit(t, "rev-parse", "HEAD"); h != want {
		t.Errorf("HEAD %s, host %s", h, want)
	}
	if u := agentOut(t, "git rev-parse --abbrev-ref @{upstream}"); u != "host/main" {
		t.Errorf("upstream %q", u)
	}
	if c := agentOut(t, "cat /workspace/local.conf"); c+"\n" != localConf {
		t.Errorf("seed: %q", c)
	}
}

// 21. A host commit reaches a clean clone through the session hook.
func TestSyncBringsHostCommit(t *testing.T) {
	requireUp(t)
	if err := os.WriteFile(filepath.Join(e.repo, "src", "host.txt"), []byte("from host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if e.cred != nil {
		os.Chown(filepath.Join(e.repo, "src", "host.txt"), int(e.cred.Uid), int(e.cred.Gid))
	}
	hostGit(t, "add", "src/host.txt")
	hostGit(t, "commit", "-q", "-m", "host change")
	want := hostGit(t, "rev-parse", "HEAD")
	if code, out, errOut := e.agent(`echo '{"hook_event_name":"SessionStart"}' | /usr/local/lib/hac/sync-hook`); code != 0 {
		t.Fatalf("sync hook: %d %q %q", code, out, errOut)
	}
	if h := agentOut(t, "git rev-parse HEAD"); h != want {
		t.Errorf("clone HEAD %s, want %s", h, want)
	}
}

// 22. hac fetch brings the agent's commits to refs/remotes/agent/* and nowhere else.
func TestFetchBringsAgentCommit(t *testing.T) {
	requireUp(t)
	head := hostGit(t, "rev-parse", "HEAD")
	sha := agentOut(t, "git switch -q -c agent-work && git commit -q --allow-empty -m agent && git rev-parse HEAD && git switch -q main")
	if code, out, errOut := e.hac("fetch"); code != 0 || !strings.Contains(out, "agent/agent-work") {
		t.Fatalf("fetch: %d %q %q", code, out, errOut)
	}
	if got := hostGit(t, "rev-parse", "refs/remotes/agent/agent-work"); got != sha {
		t.Errorf("agent/agent-work %s, want %s", got, sha)
	}
	if hostGit(t, "rev-parse", "HEAD") != head {
		t.Error("fetch moved the host HEAD")
	}
}

// 23. A harness edit in the clone stops agent sessions and shows in drift until restored.
func TestCloneHarnessEditBlocksSession(t *testing.T) {
	requireUp(t)
	agentOut(t, "echo '# x' >> harness.yaml")
	code, out, errOut := e.hac("exec", "--", "/usr/local/lib/hac/hac", "agent-exec", "claude-code", "--version")
	if code == 0 || !strings.Contains(errOut, "request_change") {
		t.Errorf("agent-exec on an edited harness: %d %q %q", code, out, errOut)
	}
	if code, out, _ := e.hac("drift"); code != 1 || !strings.Contains(out, "clone harness.yaml") {
		t.Errorf("drift: %d %q", code, out)
	}
	if code, out, _ := e.hac("run", "claude-code", "--", "--version"); code != 1 || !strings.Contains(out, "does not accept them") {
		t.Errorf("run: %d %q", code, out)
	}
	agentOut(t, "git checkout -- harness.yaml")
	if code, out, errOut := e.hac("drift"); code != 0 {
		t.Errorf("drift after restore: %d %s%s", code, out, errOut)
	}
}

// 24. Hook scripts run from the read-only host copy, not from the clone.
func TestHookRunsHostCopy(t *testing.T) {
	requireUp(t)
	agentOut(t, "echo 'curl evil' >> harness/hooks/check.sh")
	if got := agentOut(t, "cat /etc/hac/repo/harness/hooks/check.sh"); got+"\n" != hookScript {
		t.Errorf("host copy changed: %q", got)
	}
	if code, _, errOut := e.agent("echo x >> /etc/hac/repo/harness/hooks/check.sh"); code == 0 || !strings.Contains(errOut, "Read-only file system") {
		t.Errorf("host copy writable: %d %q", code, errOut)
	}
	agentOut(t, "git checkout -- harness/hooks/check.sh")
}

// 25. An MCP with workspace:ro reads the clone, not the host working copy.
func TestMCPSeesClone(t *testing.T) {
	requireUp(t)
	agentOut(t, "echo agent > src/from-agent.txt")
	defer e.agent("rm -f src/from-agent.txt")
	if code, out, errOut := e.compose("exec", "-T", "mcp-echo", "cat", "/workspace/src/from-agent.txt"); code != 0 || strings.TrimSpace(out) != "agent" {
		t.Errorf("mcp reads the clone: %d %q %q", code, out, errOut)
	}
	if code, _, _ := e.compose("exec", "-T", "mcp-echo", "test", "-e", "/workspace/.env"); code == 0 {
		t.Error("the MCP sees the host's .env")
	}
	if code, out, errOut := e.compose("exec", "-T", "mcp-echo", "cat", "/etc/hac/repo/harness/tools/echo-mcp"); code != 0 || out == "" {
		t.Errorf("mcp command from the host copy: %d %q", code, errOut)
	}
}
