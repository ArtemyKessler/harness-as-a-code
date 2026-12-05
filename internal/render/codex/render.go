// Package codex renders the Codex system layer (spec §5.5).
package codex

import (
	"bytes"
	"fmt"
	"io/fs"

	"github.com/pelletier/go-toml/v2"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

const (
	Agent      = "codex"
	SystemDir  = "/etc/codex"
	SkillsDir  = SystemDir + "/skills"
	AgentsMD   = render.AgentHome + "/.codex/AGENTS.md"
	ProtectCmd = "/usr/local/lib/hac/protect-paths" // shipped by the compose backend (plan 3)
)

type mcpServer struct {
	URL string `toml:"url"`
}

type config struct {
	Model          string               `toml:"model,omitempty"`
	ApprovalPolicy string               `toml:"approval_policy"`
	SandboxMode    string               `toml:"sandbox_mode"`
	Features       map[string]bool      `toml:"features"`
	ShellEnv       shellEnv             `toml:"shell_environment_policy"`
	MCPServers     map[string]mcpServer `toml:"mcp_servers,omitempty"`
}

type shellEnv struct {
	Set map[string]string `toml:"set"`
}

type hookCmd struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type hookGroup struct {
	Matcher string    `json:"matcher"`
	Hooks   []hookCmd `json:"hooks"`
}

// Render produces config.toml, hooks.json, rules/harness.rules, AGENTS.md and skills.
func Render(r *spec.Resolved, fsys fs.FS) (render.FileSet, []render.Warning, error) {
	e := r.Effective
	out := render.FileSet{}
	var warns []render.Warning

	cfg := config{
		Model:          e.Model[Agent],
		ApprovalPolicy: "never",
		SandboxMode:    "danger-full-access", // the container is the boundary (Q10)
		Features:       map[string]bool{"memories": false},
		ShellEnv:       shellEnv{Set: map[string]string{"HAC_SANDBOX": "1"}},
	}
	if e.Autonomy == "prompt" {
		cfg.ApprovalPolicy, cfg.SandboxMode = "on-request", "workspace-write"
	}
	for name := range e.MCP {
		if cfg.MCPServers == nil {
			cfg.MCPServers = map[string]mcpServer{}
		}
		cfg.MCPServers[name] = mcpServer{URL: render.MCPURL(name)}
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "# %s\n", render.GeneratedHeader)
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(cfg); err != nil {
		return nil, nil, err
	}
	out[SystemDir+"/config.toml"] = buf.Bytes()

	var rules bytes.Buffer
	fmt.Fprintf(&rules, "# %s\n", render.GeneratedHeader)
	for _, set := range []struct {
		perms    []string
		decision string
	}{{e.Permissions.Allow, "allow"}, {e.Permissions.Deny, "forbidden"}} {
		for _, p := range set.perms {
			if rule, ok := PrefixRule(p, set.decision); ok {
				rules.WriteString(rule + "\n")
			} else if !isMCPTool(p) {
				warns = append(warns, render.Warning{Agent: Agent, Feature: "permissions",
					Msg: p + " not expressible in codex; enforced only by sandbox"})
			}
		}
	}
	out[SystemDir+"/rules/harness.rules"] = rules.Bytes()

	pre := []hookGroup{{Matcher: "apply_patch|Edit|Write", Hooks: []hookCmd{{Type: "command", Command: ProtectCmd}}}}
	for _, h := range e.Hooks.PreTool {
		pre = append(pre, hookGroup{Matcher: h.Match, Hooks: []hookCmd{{Type: "command", Command: render.WorkspacePath(h.Run)}}})
	}
	out[SystemDir+"/hooks.json"] = render.JSON(map[string]any{"hooks": map[string]any{"PreToolUse": pre}})

	instr, err := render.Instructions(r, fsys)
	if err != nil {
		return nil, nil, err
	}
	out[AgentsMD] = instr

	sw, err := render.CopySkills(r, fsys, Agent, SkillsDir, out)
	if err != nil {
		return nil, nil, err
	}
	return out, append(warns, sw...), nil
}

// isMCPTool reports MCP tool permissions; Codex has no per-tool allow list, so they need no warning.
func isMCPTool(p string) bool { return len(p) > 5 && p[:5] == "mcp__" }
