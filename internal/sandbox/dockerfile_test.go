package sandbox

import (
	"strings"
	"testing"
)

var agentImg = AgentImage{
	Base: DefaultBase, Runtime: "hac-runtime:dev", UID: 1000, GID: 1000,
	Agents: []AgentInstall{{Agent: "claude-code", Package: "@anthropic-ai/claude-code", Version: "2.1.337"},
		{Agent: "codex", Package: "@openai/codex", Version: "0.174.0"}},
}

func TestAgentDockerfileGolden(t *testing.T) {
	golden(t, "agent.Dockerfile.golden", AgentDockerfile(agentImg))
}

func TestAgentDockerfileKeyLines(t *testing.T) {
	d := string(AgentDockerfile(agentImg))
	for _, want := range []string{
		"FROM hac-runtime:dev AS hac\n", "FROM " + DefaultBase + "\n",
		"npm install -g --no-fund --no-audit @anthropic-ai/claude-code@2.1.337 @openai/codex@0.174.0",
		"exec /usr/local/lib/hac/hac agent-exec claude-code",
		"AllowTcpForwarding no", "AllowAgentForwarding no", "PermitTunnel no", "AuthorizedKeysFile /etc/hac/authorized_keys",
		`ENTRYPOINT ["/usr/local/lib/hac/hac","sandbox-init"]`,
	} {
		if !strings.Contains(d, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestMCPDockerfileGolden(t *testing.T) {
	img, err := MCPDockerfile(MCPImage{Runtime: "hac-runtime:dev", From: "ghcr.io/github/github-mcp-server@sha256:" + strings.Repeat("a", 64),
		Command: []string{"/server/github-mcp-server", "stdio"}})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "mcp-image.Dockerfile.golden", img)
	cmd, err := MCPDockerfile(MCPImage{Runtime: "hac-runtime:dev", From: "hac-base-x:abc", Command: []string{"/workspace/harness/tools/pg-mcp"}})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "mcp-command.Dockerfile.golden", cmd)
}

func TestMCPDockerfileNoEntrypoint(t *testing.T) {
	if _, err := MCPDockerfile(MCPImage{Runtime: "r", From: "x"}); err == nil || !strings.Contains(err.Error(), "image has no entrypoint") {
		t.Fatal(err)
	}
}

func TestDevcontainerGolden(t *testing.T) {
	golden(t, "devcontainer.golden.json", Devcontainer("hac-app-12345678"))
}

func TestImageTagChangesWithContent(t *testing.T) {
	a, b := ImageTag("hac-agent-p", []byte("x")), ImageTag("hac-agent-p", []byte("y"))
	if a == b || !strings.HasPrefix(a, "hac-agent-p:") || len(a) != len("hac-agent-p:")+12 {
		t.Fatal(a, b)
	}
}
