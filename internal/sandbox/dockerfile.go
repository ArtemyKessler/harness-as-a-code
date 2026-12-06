package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// AgentInstall is one agent CLI pinned by harness.lock.
type AgentInstall struct{ Agent, Package, Version string }

// AgentImage are the inputs of the agent container image.
type AgentImage struct {
	Base, Runtime string
	Agents        []AgentInstall // sorted by Agent
	UID, GID      int
}

const sshdConfig = `Port 2222
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin no
AllowUsers agent
AuthorizedKeysFile /etc/hac/authorized_keys
HostKey /var/lib/hac-ssh/ssh_host_ed25519_key
AllowTcpForwarding no
AllowStreamLocalForwarding no
PermitTunnel no
X11Forwarding no
AllowAgentForwarding no
PermitUserEnvironment no
SetEnv HAC_SANDBOX=1
`

// BaseToolsCheck succeeds when the base already has what the agent image needs, so a
// prepared (or air-gapped) base builds without apt; otherwise apt installs it (Debian/Ubuntu).
const BaseToolsCheck = "command -v sshd >/dev/null && command -v git >/dev/null && command -v curl >/dev/null" +
	" && command -v bash >/dev/null && command -v update-ca-certificates >/dev/null"

// AgentDockerfile renders the agent image: locked agent CLIs behind the one-agent wrapper,
// the hac helpers, sshd for Claude Desktop and a user matching the host UID/GID.
func AgentDockerfile(in AgentImage) []byte {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	w("# %s\n", render.GeneratedHeader)
	w("FROM %s AS hac\nFROM %s\nUSER root\n", in.Runtime, in.Base)
	w("RUN command -v node >/dev/null && command -v npm >/dev/null \\\n")
	w("    || { echo \"hac: runtime base must have node>=20 and npm\" >&2; exit 1; }\n")
	w("RUN %s \\\n", BaseToolsCheck)
	w("    || { apt-get update \\\n")
	w("    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends openssh-server git ca-certificates curl bash \\\n")
	w("    && rm -rf /var/lib/apt/lists/*; }\n")
	if len(in.Agents) > 0 {
		pkgs := make([]string, len(in.Agents))
		for i, a := range in.Agents {
			pkgs[i] = a.Package + "@" + a.Version
		}
		w("RUN npm install -g --no-fund --no-audit %s && npm cache clean --force\n", strings.Join(pkgs, " "))
	}
	w("COPY --from=hac /hac/ /usr/local/lib/hac/\n")
	w("RUN set -e; mkdir -p /usr/local/lib/hac/real; bin=\"$(npm prefix -g)/bin\"")
	for _, a := range in.Agents {
		bin := incontainer.AgentBins[a.Agent]
		w("; \\\n    ln -s \"$(readlink -f \"$bin/%[1]s\")\" /usr/local/lib/hac/real/%[1]s; rm -f \"$bin/%[1]s\"", bin)
		w("; \\\n    printf '#!/bin/sh\\nexec /usr/local/lib/hac/hac agent-exec %s \"$@\"\\n' > \"$bin/%s\"; chmod 0755 \"$bin/%s\"", a.Agent, bin, bin)
	}
	w("\n")
	w("RUN set -e; mkdir -p %s; for h in %s; do \\\n", incontainer.GitHooksDir, strings.Join(incontainer.GitHookNames, " "))
	w("      printf '#!/bin/sh\\nexec /usr/local/lib/hac/hac git-hook %%s \"$@\"\\n' \"$h\" > %s/\"$h\"; chmod 0755 %s/\"$h\"; done\n",
		incontainer.GitHooksDir, incontainer.GitHooksDir)
	w("RUN set -e; getent group %[2]d >/dev/null || groupadd -g %[2]d agent; \\\n", in.UID, in.GID)
	w("    if old=\"$(getent passwd %[1]d | cut -d: -f1)\" && [ -n \"$old\" ]; then \\\n", in.UID)
	w("      [ \"$old\" = agent ] || usermod -l agent -d /home/agent -m \"$old\"; usermod -g %[2]d -s /bin/bash agent; \\\n", in.UID, in.GID)
	w("    else useradd -m -d /home/agent -u %[1]d -g %[2]d -s /bin/bash agent; fi; \\\n", in.UID, in.GID)
	w("    usermod -p '*' agent; \\\n")
	w("    mkdir -p /home/agent/.claude /home/agent/.codex /workspace /etc/hac /var/lib/hac-ssh; chown -R %[1]d:%[2]d /home/agent; chown %[1]d:%[2]d /workspace; \\\n", in.UID, in.GID)
	// login volumes are populated from these directories on first mount, so a new volume is
	// owned by the host user; the credentials files are symlinks into them (agent login design §5.1)
	var authDirs, links []string
	for _, a := range []string{"claude-code", "codex"} {
		authDirs = append(authDirs, path.Join(auth.VolumeDir, a))
		link, target := auth.CredFile(a)
		links = append(links, fmt.Sprintf("ln -s %s %s", target, link))
	}
	w("    mkdir -p %[3]s; chown %[1]d:%[2]d %[3]s; %[4]s; chown -h %[1]d:%[2]d %[5]s\n", in.UID, in.GID,
		strings.Join(authDirs, " "), strings.Join(links, "; "), strings.Join(credLinks(), " "))
	w("RUN printf '%s' > /etc/ssh/sshd_config.d/hac.conf\n", strings.ReplaceAll(sshdConfig, "\n", `\n`))
	w("ENV HAC_SANDBOX=1\nWORKDIR %s\n", render.Workspace)
	w("ENTRYPOINT [\"/usr/local/lib/hac/hac\",\"sandbox-init\"]\n")
	return []byte(b.String())
}

// MCPImage are the inputs of an MCP container image.
type MCPImage struct {
	Runtime string
	From    string   // "<ref>@sha256:…" for image MCPs; the agent base for command MCPs
	Command []string // image MCPs: the image's Entrypoint+Cmd; command MCPs: ["/workspace/<command>"]
}

// MCPDockerfile wraps the MCP server in hac mcp-bridge, serving it at :8080/mcp.
func MCPDockerfile(in MCPImage) ([]byte, error) {
	if len(in.Command) == 0 {
		return nil, fmt.Errorf("%s: image has no entrypoint", in.From)
	}
	cmd, _ := json.Marshal(in.Command)
	return []byte(fmt.Sprintf(`# %s
FROM %s AS hac
FROM %s
COPY --from=hac /hac/hac /hac/hac
ENTRYPOINT ["/hac/hac","mcp-bridge","--listen",":8080","--secrets-dir","/run/hac/secrets","--"]
CMD %s
`, render.GeneratedHeader, in.Runtime, in.From, cmd)), nil
}

// Devcontainer is .devcontainer/hac/devcontainer.json: the IDE attaches to the agent service.
func Devcontainer(project string) []byte {
	return render.JSON(map[string]any{
		"name": "hac: " + project, "dockerComposeFile": []string{"../../.hac/compose.yaml"},
		"service": "agent", "workspaceFolder": render.Workspace, "remoteUser": "agent",
		"overrideCommand": false, "shutdownAction": "none",
	})
}

// ImageTag names a locally built image after its Dockerfile content.
func ImageTag(prefix string, dockerfile []byte) string {
	sum := sha256.Sum256(dockerfile)
	return prefix + ":" + hex.EncodeToString(sum[:])[:12]
}

func credLinks() []string {
	var out []string
	for _, a := range []string{"claude-code", "codex"} {
		link, _ := auth.CredFile(a)
		out = append(out, link)
	}
	return out
}
