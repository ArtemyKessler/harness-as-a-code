// Package codex renders the Codex system layer (spec §5.5).
package codex

import (
	"bytes"
	"fmt"
	"io/fs"

	"github.com/pelletier/go-toml/v2"

	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

const (
	Agent      = "codex"
	SystemDir  = "/etc/codex"
	SkillsDir  = SystemDir + "/skills"
	AgentsMD   = render.AgentHome + "/.codex/AGENTS.md"
	ProtectCmd = render.ProtectCmd // shipped by the compose backend (plan 3)
)

type mcpServer struct {
	URL string `toml:"url"`
}

type config struct {
	Model          string          `toml:"model,omitempty"`
	ApprovalPolicy string          `toml:"approval_policy"`
	SandboxMode    string          `toml:"sandbox_mode"`
	Features       map[string]bool `toml:"features"`
	ShellEnv       shellEnv        `toml:"shell_environment_policy"`
	// sign-in (agent login design §5.3); scalars before the tables
	ForcedLoginMethod        string               `toml:"forced_login_method"`
	ForcedChatGPTWorkspaceID string               `toml:"forced_chatgpt_workspace_id,omitempty"`
	CLIAuthCredentialsStore  string               `toml:"cli_auth_credentials_store"`
	MCPOAuthCredentialsStore string               `toml:"mcp_oauth_credentials_store"` // tokens of remote OAuth MCPs, in the login volume
	MCPServers               map[string]mcpServer `toml:"mcp_servers,omitempty"`
}

type shellEnv struct {
	Set map[string]string `toml:"set"`
}

// requirements.toml holds constraints user and project config cannot weaken.
type requirements struct {
	AllowedApprovalPolicies []string          `toml:"allowed_approval_policies"`
	AllowedSandboxModes     []string          `toml:"allowed_sandbox_modes"`
	Features                map[string]bool   `toml:"features"`
	MCPServers              map[string]reqMCP `toml:"mcp_servers"` // empty table disables all MCP servers
	Rules                   reqRules          `toml:"rules"`
}

type reqMCP struct {
	Identity map[string]string `toml:"identity,inline"`
}

type reqRules struct {
	PrefixRules []reqRule `toml:"prefix_rules,inline"`
}

type reqToken struct {
	Token string `toml:"token"`
}

type reqRule struct {
	Pattern       []reqToken `toml:"pattern"`
	Decision      string     `toml:"decision"`
	Justification string     `toml:"justification"`
}

func tokens(pat []string) []reqToken {
	out := make([]reqToken, len(pat))
	for i, p := range pat {
		out[i] = reqToken{Token: p}
	}
	return out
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

		ForcedLoginMethod:        "chatgpt",
		ForcedChatGPTWorkspaceID: e.AuthPolicy[Agent].Workspace,
		CLIAuthCredentialsStore:  "file",
		MCPOAuthCredentialsStore: "file",
	}
	if auth.Effective(e)[Agent].Method == auth.APIKey {
		cfg.ForcedLoginMethod = "api"
	}
	if e.Autonomy == "prompt" {
		cfg.ApprovalPolicy, cfg.SandboxMode = "on-request", "workspace-write"
	}
	cfg.MCPServers = map[string]mcpServer{render.HarnessMCP: {URL: render.MCPURL(render.HarnessMCP)}}
	for name, m := range e.MCP {
		cfg.MCPServers[name] = mcpServer{URL: render.MCPEndpoint(name, m)}
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "# %s\n", render.GeneratedHeader)
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(cfg); err != nil {
		return nil, nil, err
	}
	out[SystemDir+"/config.toml"] = buf.Bytes()
	// managed_config.toml overrides user and project config.toml at startup; system config.toml does not.
	out[SystemDir+"/managed_config.toml"] = buf.Bytes()

	req := requirements{
		AllowedApprovalPolicies: []string{cfg.ApprovalPolicy},
		AllowedSandboxModes:     []string{cfg.SandboxMode},
		Features:                map[string]bool{"memories": false},
		MCPServers:              map[string]reqMCP{render.HarnessMCP: {Identity: map[string]string{"url": render.MCPURL(render.HarnessMCP)}}},
	}
	for name, m := range e.MCP {
		req.MCPServers[name] = reqMCP{Identity: map[string]string{"url": render.MCPEndpoint(name, m)}}
	}
	var rules bytes.Buffer
	fmt.Fprintf(&rules, "# %s\n", render.GeneratedHeader)
	for _, set := range []struct {
		perms    []string
		decision string
	}{{e.Permissions.Allow, "allow"}, {e.Permissions.Deny, "forbidden"}} {
		for _, p := range set.perms {
			if rule, ok := PrefixRule(p, set.decision); ok {
				rules.WriteString(rule + "\n")
				if set.decision == "forbidden" {
					pat, _ := Pattern(p)
					req.Rules.PrefixRules = append(req.Rules.PrefixRules, reqRule{Pattern: tokens(pat), Decision: "forbidden", Justification: "denied by harness.yaml"})
				}
			} else if !isMCPTool(p) {
				warns = append(warns, render.Warning{Agent: Agent, Feature: "permissions",
					Msg: p + " not expressible in codex rules; not granted there, enforced only by sandbox"})
			}
		}
	}
	out[SystemDir+"/rules/harness.rules"] = rules.Bytes()

	var rb bytes.Buffer
	fmt.Fprintf(&rb, "# %s\n", render.GeneratedHeader)
	if err := toml.NewEncoder(&rb).Encode(req); err != nil {
		return nil, nil, err
	}
	out[SystemDir+"/requirements.toml"] = rb.Bytes()

	audit := []hookCmd{{Type: "command", Command: render.AuditCmd}}
	sync := []hookGroup{{Matcher: "*", Hooks: []hookCmd{{Type: "command", Command: render.SyncCmd}}}}
	pre := []hookGroup{{Matcher: "apply_patch|Edit|Write", Hooks: []hookCmd{{Type: "command", Command: ProtectCmd}}},
		{Matcher: "*", Hooks: audit}}
	for _, h := range e.Hooks.PreTool {
		pre = append(pre, hookGroup{Matcher: h.Match, Hooks: []hookCmd{{Type: "command", Command: render.HostRepoPath(h.Run)}}})
	}
	out[SystemDir+"/hooks.json"] = render.JSON(map[string]any{"hooks": map[string]any{"PreToolUse": pre,
		"SessionEnd": []hookGroup{{Matcher: "*", Hooks: audit}}, "SessionStart": sync, "UserPromptSubmit": sync}})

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
