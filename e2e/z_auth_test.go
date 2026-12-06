//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 27. Claude Code's API key comes from a host file, reaches only the agent, as a file, through apiKeyHelper.
func TestAuthAPIKeyFromFile(t *testing.T) {
	requireUp(t)
	if got := agentOut(t, "/usr/local/lib/hac/hac auth key claude-code"); got != claudeKey {
		t.Errorf("auth key = %q", got)
	}
	if s := agentOut(t, "cat /etc/claude-code/managed-settings.json"); !strings.Contains(s, `"apiKeyHelper": "/usr/local/lib/hac/hac auth key claude-code"`) ||
		!strings.Contains(s, `"forceLoginMethod": "console"`) {
		t.Errorf("managed settings: %s", s)
	}
	code, ids, _ := e.compose("ps", "-q")
	if code != 0 {
		t.Fatal("compose ps -q")
	}
	for _, id := range strings.Fields(ids) {
		if _, insp, _ := e.cmd("docker", "inspect", id); strings.Contains(insp, claudeKey) {
			t.Errorf("docker inspect %s shows the key", id)
		}
	}
	if code, _, _ := e.compose("exec", "-T", "mcp-echo", "ls", "/run/hac/auth"); code == 0 {
		t.Error("the MCP sees /run/hac/auth")
	}
	// the real CLI picks the key up from the helper, offline
	if out := agentOut(t, "claude auth status --json || true"); !strings.Contains(out, `"loggedIn": true`) || !strings.Contains(out, `"authMethod": "api_key_helper"`) {
		t.Errorf("claude auth status: %s", out)
	}
}

// 28. Neither the key nor a token is in the environment of project commands.
func TestAuthKeyNotInExecEnv(t *testing.T) {
	requireUp(t)
	out := agentOut(t, "env")
	if strings.Contains(out, claudeKey) || strings.Contains(out, "CLAUDE_CODE_OAUTH_TOKEN") || strings.Contains(out, "ANTHROPIC_API_KEY") {
		t.Errorf("env: %s", out)
	}
}

// 29. The subscription login lives in the profile's volume, survives down/up and is not part of the project.
func TestAuthVolumeSurvivesDown(t *testing.T) {
	requireUp(t)
	if out := agentOut(t, "readlink ~/.codex/auth.json"); out != "/var/lib/hac/auth/codex/auth.json" {
		t.Fatalf("auth.json link: %q", out)
	}
	agentOut(t, `echo '{"probe":"e2e"}' > ~/.codex/auth.json`)
	_, mp, _ := e.cmd("docker", "volume", "inspect", "-f", "{{.Mountpoint}}", codexAuthVolume)
	if b, err := os.ReadFile(filepath.Join(strings.TrimSpace(mp), "auth.json")); err != nil || !strings.Contains(string(b), "e2e") {
		t.Errorf("volume file: %q %v", b, err)
	}
	if _, labels, _ := e.cmd("docker", "volume", "inspect", "-f", "{{json .Labels}}", codexAuthVolume); strings.Contains(labels, "com.docker.compose.project") {
		t.Errorf("login volume belongs to the compose project: %s", labels)
	}
	if code, out, errOut := e.hac("down"); code != 0 {
		t.Fatalf("down: %d %s%s", code, out, errOut)
	}
	if code, out, errOut := e.hac(e.upArgs()...); code != 0 {
		e.up = false
		t.Fatalf("up: %d\n%s%s", code, out, errOut)
	}
	if out := agentOut(t, "cat ~/.codex/auth.json"); !strings.Contains(out, "e2e") {
		t.Errorf("after down/up: %q", out)
	}
	if out := agentOut(t, "codex --version >/dev/null 2>&1; readlink ~/.codex/auth.json"); out != "/var/lib/hac/auth/codex/auth.json" {
		t.Errorf("agent-exec broke the link: %q", out)
	}
	if code, out, _ := e.hac("auth", "status"); code != 0 || !strings.Contains(out, "codex: subscription profile=e2e-test") ||
		!strings.Contains(out, "claude-code: api_key secret=CLAUDE_KEY (file)") {
		t.Errorf("auth status: %d %s", code, out)
	}
}

// 30. Login hosts follow the chosen method: Codex's subscription hosts are open, Claude's are not (it uses a key).
func TestAuthHostsEgress(t *testing.T) {
	requireUp(t)
	connect := func(host string) string {
		_, out, _ := e.agent(`exec 3<>/dev/tcp/egress-agent/3128; printf 'CONNECT ` + host + `:443 HTTP/1.1\r\nHost: ` + host + `:443\r\n\r\n' >&3; timeout 5 head -c 200 <&3 || true`)
		return out
	}
	if out := connect("chatgpt.com"); strings.Contains(out, " 403") {
		t.Errorf("chatgpt.com denied: %q", out)
	}
	if out := connect("claude.ai"); !strings.Contains(out, " 403") {
		t.Errorf("claude.ai not denied for an API key login: %q", out)
	}
}

// 31. The agents' own sign-in commands hac login drives exist in the pinned versions.
func TestAuthNativeCommandsExist(t *testing.T) {
	requireUp(t)
	agentOut(t, "/usr/local/lib/hac/real/claude auth login --help")
	if out := agentOut(t, "/usr/local/lib/hac/real/codex login --help 2>&1"); !strings.Contains(out, "--device-auth") {
		t.Errorf("codex login --help: %s", out)
	}
}
