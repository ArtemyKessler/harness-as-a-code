// Package spec defines the harness declaration model and loads it from harness.yaml.
package spec

import (
	"fmt"
	"path"

	"gopkg.in/yaml.v3"
)

// Harness is one layer of the declaration (harness.yaml or harness.local.yaml).
type Harness struct {
	Version      int                     `yaml:"version"`
	Agents       map[string]Agent        `yaml:"agents"`
	Runtime      Runtime                 `yaml:"runtime"`
	Instructions []string                `yaml:"instructions"`
	Skills       []string                `yaml:"skills"`
	MCP          map[string]MCP          `yaml:"mcp"`
	Hooks        Hooks                   `yaml:"hooks"`
	Permissions  Permissions             `yaml:"permissions"`
	Network      Network                 `yaml:"network"`
	Model        map[string]string       `yaml:"model"`
	Volumes      []string                `yaml:"volumes"`
	Autonomy     string                  `yaml:"autonomy"`
	Secrets      map[string]SecretSource `yaml:"secrets"`
	Workspace    Workspace               `yaml:"workspace"`
	Auth         map[string]AuthChoice   `yaml:"auth"`        // personal layer only
	AuthPolicy   map[string]AuthRule     `yaml:"auth_policy"` // team layer only
	// dev services design (plan 5c); all team layer only
	Services  map[string]Service `yaml:"services"`
	Generated []string           `yaml:"generated"`
	AppEnv    map[string]string  `yaml:"app_env"`
	AgentEnv  []string           `yaml:"agent_env"`
	Exec      Exec               `yaml:"exec"`
}

// Service is a sandbox service container (dev services design §4.1).
type Service struct {
	Image   string            `yaml:"image"`
	Env     map[string]string `yaml:"env"`     // non-secret; ${gen.<name>} is filled in
	Ready   []string          `yaml:"ready"`   // healthcheck command
	Data    string            `yaml:"data"`    // absolute path kept in a named volume
	Forward []string          `yaml:"forward"` // "<local port>:<service port>" on 127.0.0.1 of agent and exec
}

// Exec is what hac exec --secrets may use (dev services design §5).
type Exec struct {
	Secrets []string `yaml:"secrets"`
	Network []string `yaml:"network"`
}

// AuthChoice is how the developer signs an agent in (agent login design §4.1).
type AuthChoice struct {
	Method  string `yaml:"method"`  // subscription | setup_token | api_key
	Secret  string `yaml:"secret"`  // name in the personal secrets map (api_key, setup_token)
	Profile string `yaml:"profile"` // subscription only; selects the login volume
}

// AuthRule restricts how developers may sign an agent in (agent login design §4.2).
type AuthRule struct {
	Methods   []string `yaml:"methods"`   // empty = all
	Org       string   `yaml:"org"`       // Claude Code forceLoginOrgUUID
	Workspace string   `yaml:"workspace"` // Codex forced_chatgpt_workspace_id
}

// Workspace configures the agent's clone (agent clone design §4.5). Team layer only.
type Workspace struct {
	Seed []SeedEntry `yaml:"seed"`
}

// SeedEntry copies a non-secret host file into the agent's clone when it is created.
// YAML: a path (From == To) or a one-pair map {from: to}.
type SeedEntry struct {
	From, To string
}

// UnmarshalYAML accepts "path" or {from: to}.
func (s *SeedEntry) UnmarshalYAML(n *yaml.Node) error {
	switch {
	case n.Kind == yaml.ScalarNode:
		s.From, s.To = n.Value, n.Value
		return nil
	case n.Kind == yaml.MappingNode && len(n.Content) == 2 && n.Content[0].Kind == yaml.ScalarNode && n.Content[1].Kind == yaml.ScalarNode:
		s.From, s.To = n.Content[0].Value, n.Content[1].Value
		return nil
	}
	return fmt.Errorf("line %d: workspace.seed entry must be a path or one {from: to} pair", n.Line)
}

// Agent pins a supported agent CLI. Keys of Harness.Agents: "claude-code", "codex".
type Agent struct {
	Version string `yaml:"version"`
}

type Runtime struct {
	Backend string `yaml:"backend"`
	Base    string `yaml:"base"`
	Image   string `yaml:"image"`  // registry repository of the CI-built base image (plan 6)
	Attest  bool   `yaml:"attest"` // verify GitHub artifact attestations of the base image
}

// ContextDir is the build context of a runtime.base Dockerfile: its directory.
func ContextDir(base string) string { return path.Dir(path.Clean(base)) }

// MCP is an MCP server. Exactly one of Image, Command, Package or URL is set (Kind).
// All but URL with auth: oauth run in their own container behind the bridge.
type MCP struct {
	Image   string            `yaml:"image"`
	Command string            `yaml:"command"`
	Package string            `yaml:"package"` // npm:<name>@<range> | pypi:<name><specifier>
	URL     string            `yaml:"url"`     // remote streamable HTTP server
	Auth    string            `yaml:"auth"`    // url only: none (default) | header | oauth
	Headers map[string]string `yaml:"headers"` // auth: header; values may hold ${SECRET}
	Args    []string          `yaml:"args"`    // appended to the server command
	Env     map[string]string `yaml:"env"`     // non-secret environment of the server
	Bin     string            `yaml:"bin"`     // package executable when it differs from the package name
	Secrets []string          `yaml:"secrets"`
	Network *[]string         `yaml:"network"` // nil = not declared
	Mounts  []string          `yaml:"mounts"`
}

type Hooks struct {
	PreTool []HookRule `yaml:"pre_tool"`
}

type HookRule struct {
	Match string `yaml:"match"`
	Run   string `yaml:"run"`
}

type Permissions struct {
	Allow []string `yaml:"allow"`
	Deny  []string `yaml:"deny"`
}

type Network struct {
	Egress     []string `yaml:"egress"`
	Registries []string `yaml:"registries"`
}

// SecretSource is where a personal secret comes from; exactly one field is set.
type SecretSource struct {
	Env      string    `yaml:"env"`
	File     string    `yaml:"file"`
	Keychain *Keychain `yaml:"keychain"`
}

// Keychain names an entry of the OS keychain (macOS Keychain, Linux libsecret).
type Keychain struct {
	Service string `yaml:"service"`
	Account string `yaml:"account"`
}

// SupportedAgents lists agent keys hac can render.
var SupportedAgents = []string{"claude-code", "codex"}

// ValidMounts are the only mounts an MCP container may request.
var ValidMounts = []string{"workspace:ro", "workspace:rw"}
