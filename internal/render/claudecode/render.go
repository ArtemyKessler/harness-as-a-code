// Package claudecode renders the Claude Code managed layer (spec §5.5).
package claudecode

import (
	"io/fs"
	"slices"

	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

const (
	Agent      = "claude-code"
	ManagedDir = "/etc/claude-code"
	SkillsDir  = render.AgentHome + "/.claude/skills"
)

type hookCmd struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type hookGroup struct {
	Matcher string    `json:"matcher"`
	Hooks   []hookCmd `json:"hooks"`
}

type permissions struct {
	Allow       []string `json:"allow"`
	Deny        []string `json:"deny"`
	DefaultMode string   `json:"defaultMode"`
}

type settings struct {
	Comment     string                 `json:"$comment"`
	Permissions permissions            `json:"permissions"`
	Hooks       map[string][]hookGroup `json:"hooks,omitempty"`
	Env         map[string]string      `json:"env"`
	Model       string                 `json:"model,omitempty"`
	// sign-in (agent login design §5.3)
	ForceLoginMethod  string `json:"forceLoginMethod,omitempty"`
	ForceLoginOrgUUID string `json:"forceLoginOrgUUID,omitempty"`
	APIKeyHelper      string `json:"apiKeyHelper,omitempty"`
	// Project and user settings cannot add permission rules or hooks (spec Q9).
	AllowManagedPermissionRulesOnly bool `json:"allowManagedPermissionRulesOnly"`
	AllowManagedHooksOnly           bool `json:"allowManagedHooksOnly"`
}

type mcpServer struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// Render produces managed-settings.json, managed-mcp.json, CLAUDE.md and skills.
func Render(r *spec.Resolved, fsys fs.FS) (render.FileSet, []render.Warning, error) {
	e := r.Effective
	out := render.FileSet{}

	deny := slices.Clone(e.Permissions.Deny)
	for _, p := range render.ProtectedPaths {
		abs := "/" + render.WorkspacePath(p) // "//" prefix = absolute path in Claude Code rules
		deny = append(deny, "Edit("+abs+")", "Write("+abs+")")
	}
	mode := "bypassPermissions"
	if e.Autonomy == "prompt" {
		mode = "default"
	}
	s := settings{
		Comment:     render.GeneratedHeader,
		Permissions: permissions{Allow: nonNil(e.Permissions.Allow), Deny: deny, DefaultMode: mode},
		Env:         map[string]string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1", "HAC_SANDBOX": "1"},
		Model:       e.Model[Agent],

		AllowManagedPermissionRulesOnly: true,
		AllowManagedHooksOnly:           true,
	}
	switch auth.Effective(e)[Agent].Method {
	case auth.APIKey:
		s.ForceLoginMethod, s.APIKeyHelper = "console", render.AuthKeyCmd
	default:
		s.ForceLoginMethod = "claudeai"
	}
	s.ForceLoginOrgUUID = e.AuthPolicy[Agent].Org
	audit := []hookCmd{{Type: "command", Command: render.AuditCmd}}
	sync := []hookCmd{{Type: "command", Command: render.SyncCmd}}
	s.Hooks = map[string][]hookGroup{
		"PreToolUse": {
			{Matcher: "Edit|Write|MultiEdit|NotebookEdit", Hooks: []hookCmd{{Type: "command", Command: render.ProtectCmd}}},
			{Matcher: "*", Hooks: audit},
		},
		"SessionEnd":       {{Matcher: "*", Hooks: audit}},
		"SessionStart":     {{Matcher: "*", Hooks: sync}},
		"UserPromptSubmit": {{Matcher: "*", Hooks: sync}},
	}
	for _, h := range e.Hooks.PreTool {
		s.Hooks["PreToolUse"] = append(s.Hooks["PreToolUse"], hookGroup{
			Matcher: h.Match,
			Hooks:   []hookCmd{{Type: "command", Command: render.HostRepoPath(h.Run)}},
		})
	}
	out[ManagedDir+"/managed-settings.json"] = render.JSON(s)

	servers := map[string]mcpServer{render.HarnessMCP: {Type: "http", URL: render.MCPURL(render.HarnessMCP)}}
	for name, m := range e.MCP {
		servers[name] = mcpServer{Type: "http", URL: render.MCPEndpoint(name, m)}
	}
	out[ManagedDir+"/managed-mcp.json"] = render.JSON(map[string]any{"mcpServers": servers})

	instr, err := render.Instructions(r, fsys)
	if err != nil {
		return nil, nil, err
	}
	out[ManagedDir+"/CLAUDE.md"] = instr

	warns, err := render.CopySkills(r, fsys, Agent, SkillsDir, out)
	if err != nil {
		return nil, nil, err
	}
	return out, warns, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
