// Package spec defines the harness declaration model and loads it from harness.yaml.
package spec

import (
	"fmt"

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
}

// MCP is an MCP server run in its own container. Exactly one of Image or Command is set.
type MCP struct {
	Image   string    `yaml:"image"`
	Command string    `yaml:"command"`
	Secrets []string  `yaml:"secrets"`
	Network *[]string `yaml:"network"` // nil = not declared
	Mounts  []string  `yaml:"mounts"`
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

type SecretSource struct {
	Env  string `yaml:"env"`
	File string `yaml:"file"`
}

// SupportedAgents lists agent keys hac can render.
var SupportedAgents = []string{"claude-code", "codex"}

// ValidMounts are the only mounts an MCP container may request.
var ValidMounts = []string{"workspace:ro", "workspace:rw"}
