package sandbox

import (
	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
	"os"
	"os/exec"
	"path/filepath"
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
		"usermod -p '*' agent", // "!" (locked) makes sshd refuse keys when UsePAM is off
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
	for name, in := range map[string]MCPImage{
		"mcp-npm.Dockerfile.golden": {Kind: "package", Runtime: "hac-runtime:dev", From: DefaultBase, Context: "mcp-gh", Locked: true,
			Package: spec.Package{Eco: "npm", Name: "@modelcontextprotocol/server-github", Spec: "^2025"}, Version: "2025.4.8", Args: []string{"--toolsets", "repos"}},
		"mcp-pypi.Dockerfile.golden": {Kind: "package", Runtime: "hac-runtime:dev", From: UVImage, Context: "mcp-fetch", Locked: true,
			Package: spec.Package{Eco: "pypi", Name: "mcp-server-fetch"}, Version: "2025.4.7"},
		"mcp-relay.Dockerfile.golden": {Kind: "url", Runtime: "hac-runtime:dev", Upstream: "https://mcp.example.com/mcp",
			Headers: map[string]string{"Authorization": "Bearer ${REMOTE_TOKEN}"}},
	} {
		b, err := MCPDockerfile(in)
		if err != nil {
			t.Fatal(err)
		}
		golden(t, name, b)
	}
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

// A base that already carries the tools (a prepared or air-gapped base) must not need apt.
func TestAgentBaseToolsCheck(t *testing.T) {
	if !strings.Contains(string(AgentDockerfile(agentImg)), "RUN "+BaseToolsCheck+" \\\n    || { apt-get update") {
		t.Fatal("apt-get is not guarded by BaseToolsCheck")
	}
	dir := t.TempDir()
	run := func() error {
		cmd := exec.Command("/bin/sh", "-c", BaseToolsCheck)
		cmd.Env = []string{"PATH=" + dir}
		return cmd.Run()
	}
	tools := []string{"sshd", "git", "curl", "bash", "update-ca-certificates"}
	for _, tool := range tools[:4] {
		if err := os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if run() == nil {
		t.Fatal("check passed without update-ca-certificates")
	}
	if err := os.WriteFile(filepath.Join(dir, tools[4]), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatalf("check failed with all tools present: %v", err)
	}
}

func TestAgentDockerfileGitHooks(t *testing.T) {
	df := string(AgentDockerfile(AgentImage{Base: "b", Runtime: "r", UID: 1000, GID: 1000}))
	for _, h := range incontainer.GitHookNames {
		if !strings.Contains(df, " "+h) {
			t.Errorf("git hook %s missing", h)
		}
	}
	if !strings.Contains(df, incontainer.GitHooksDir) || !strings.Contains(df, "hac git-hook") {
		t.Error(df)
	}
}

// The workspace volume takes the ownership of the image's /workspace when Docker creates it:
// clone-init runs as the agent user before sandbox-init could chown it.
func TestAgentDockerfileWorkspaceOwned(t *testing.T) {
	df := string(AgentDockerfile(AgentImage{Base: "b", Runtime: "r", UID: 1234, GID: 5678}))
	if !strings.Contains(df, "chown 1234:5678 /workspace") {
		t.Fatal(df)
	}
}
