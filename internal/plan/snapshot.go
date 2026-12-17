// Package plan summarizes what a harness gives the agent and diffs two such summaries.
package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Snapshot is the reviewable state of an agent environment.
type Snapshot struct {
	Agents     map[string]string   `json:"agents"`
	Models     map[string]string   `json:"models"`
	Autonomy   string              `json:"autonomy"`
	Allow      []string            `json:"allow"`
	Deny       []string            `json:"deny"`
	Egress     map[string][]string `json:"egress"` // "agent" | "mcp:<name>" → hosts
	Registries []string            `json:"registries"`
	MCP        map[string]string   `json:"mcp"` // name → image or command
	MCPSecrets map[string][]string `json:"mcp_secrets"`
	MCPMounts  map[string][]string `json:"mcp_mounts"`
	Hooks      []string            `json:"hooks"`   // "<match>:<run>"
	Context    []ContextItem       `json:"context"` // instructions and skills
	Local      []string            `json:"local"`   // change keys that come from the personal layer
	Files      map[string]string   `json:"files"`   // "<agent>:<path>" → sha256 hex
	Warnings   []render.Warning    `json:"warnings"`
	Pins       map[string]string   `json:"pins"` // from harness.lock: "agent:<a>", "image:<key>", "skill:<entry>"
	Auth       map[string]string   `json:"auth"` // agent → "subscription profile=<p>" | "<method> secret=<NAME> (<source kind>)"
	// dev services (plan 5c): names and templates only, never values
	Services    map[string]string `json:"services,omitempty"`     // name → image (as declared)
	ServiceData map[string]string `json:"service_data,omitempty"` // name → data path
	Generated   []string          `json:"generated,omitempty"`
	AppEnv      map[string]string `json:"app_env,omitempty"` // templates, ${gen.*} unexpanded
	AgentEnv    []string          `json:"agent_env,omitempty"`
	ExecSecrets []string          `json:"exec_secrets,omitempty"`
}

type ContextItem struct {
	Source string `json:"source"`
	Layer  string `json:"layer"`
	Tokens int    `json:"tokens"`
}

func tokens(bytes int) int { return (bytes + 3) / 4 }

// Build summarizes r and its rendered files. files is keyed by agent name.
// l may be nil when there is no harness.lock yet.
func Build(r *spec.Resolved, files map[string]render.FileSet, warns []render.Warning, fsys fs.FS, l *lock.Lock) Snapshot {
	e := r.Effective
	s := Snapshot{
		Agents:     map[string]string{},
		Models:     map[string]string{},
		Autonomy:   e.Autonomy,
		Allow:      sorted(e.Permissions.Allow),
		Deny:       sorted(e.Permissions.Deny),
		Egress:     map[string][]string{},
		Registries: sorted(e.Network.Registries),
		MCP:        map[string]string{},
		MCPSecrets: map[string][]string{},
		MCPMounts:  map[string][]string{},
		Files:      map[string]string{},
		Warnings:   warns,
		Auth:       map[string]string{},
	}
	local := func(originKey, changeKey string) {
		if r.Origin[originKey] == spec.LayerLocal {
			s.Local = append(s.Local, changeKey)
		}
	}
	for a, ag := range e.Agents {
		s.Agents[a] = ag.Version
	}
	for a, m := range e.Model {
		s.Models[a] = m
		local("model."+a, "model:"+a)
	}
	if r.Origin["autonomy"] == spec.LayerLocal {
		s.Local = append(s.Local, "autonomy")
	}
	for _, a := range e.Permissions.Allow {
		local("allow:"+a, "allow:"+a)
	}
	for _, d := range e.Permissions.Deny {
		local("deny:"+d, "deny:"+d)
	}
	if len(e.Network.Egress) > 0 {
		s.Egress["agent"] = sorted(e.Network.Egress)
	}
	for a, c := range auth.Effective(e) {
		v := c.Method + " profile=" + c.Profile
		if auth.KeyFile(c.Method) != "" {
			v = c.Method + " secret=" + c.Secret + " (" + sourceKind(e.Secrets[c.Secret]) + ")"
		}
		s.Auth[a] = v
		local("auth."+a, "auth:"+a)
		who := "auth:" + a
		s.Egress[who] = auth.Hosts(a, c.Method)
		for _, h := range s.Egress[who] {
			local("auth."+a, "egress:"+who+":"+h)
		}
	}
	for name, m := range e.MCP {
		s.MCP[name] = mcpSummary(name, m, l)
		local("mcp."+name, "mcp:"+name)
		if len(m.Secrets) > 0 {
			s.MCPSecrets[name] = sorted(m.Secrets)
			for _, sec := range m.Secrets {
				local("mcp."+name, "mcp-secret:"+name+":"+sec)
			}
		}
		if len(m.Mounts) > 0 {
			s.MCPMounts[name] = sorted(m.Mounts)
			for _, mt := range m.Mounts {
				local("mcp."+name, "mcp-mount:"+name+":"+mt)
			}
		}
		who := "mcp:" + name
		if m.Kind() == "url" && m.AuthMode() == spec.AuthOAuth {
			who = "agent:mcp:" + name // the agent connects itself (import design §4.2)
			hosts := []string{}
			if m.Network != nil {
				hosts = append(hosts, *m.Network...)
			}
			if u, err := url.Parse(m.URL); err == nil && u.Host != "" {
				hosts = append(hosts, u.Host)
			}
			s.Egress[who] = sorted(hosts)
			for _, h := range s.Egress[who] {
				local("mcp."+name, "egress:"+who+":"+h)
			}
			continue
		}
		if m.Network != nil && len(*m.Network) > 0 {
			s.Egress[who] = sorted(*m.Network)
			for _, h := range *m.Network {
				local("mcp."+name, "egress:"+who+":"+h)
			}
		}
	}
	for _, h := range e.Hooks.PreTool {
		k := h.Match + ":" + path.Clean(h.Run)
		s.Hooks = append(s.Hooks, k)
		local("hook:"+h.Match+":"+h.Run, "hook:"+k)
	}
	s.Hooks = sorted(s.Hooks)
	for _, p := range r.Expanded.Instructions {
		layer := string(r.Origin["instruction:"+p])
		s.Context = append(s.Context, ContextItem{Source: p, Layer: layer, Tokens: tokens(size(fsys, p))})
		local("instruction:"+p, "context:"+p)
	}
	for _, p := range r.Expanded.Skills {
		layer := string(r.Origin["skill:"+p])
		n := 0
		if !spec.IsRemote(p) {
			n = tokens(size(fsys, p))
		}
		s.Context = append(s.Context, ContextItem{Source: p, Layer: layer, Tokens: n})
		local("skill:"+p, "context:"+p)
	}
	for agent, fset := range files {
		for p, b := range fset {
			sum := sha256.Sum256(b)
			s.Files[agent+":"+p] = hex.EncodeToString(sum[:])
		}
	}
	if len(e.Services) > 0 {
		s.Services, s.ServiceData = map[string]string{}, map[string]string{}
		for n, svc := range e.Services {
			s.Services[n] = svc.Image
			if svc.Data != "" {
				s.ServiceData[n] = svc.Data
			}
		}
	}
	s.Generated, s.AgentEnv, s.ExecSecrets = sorted(e.Generated), sorted(e.AgentEnv), sorted(e.Exec.Secrets)
	if len(e.AppEnv) > 0 {
		s.AppEnv = maps.Clone(e.AppEnv)
	}
	if len(e.Exec.Network) > 0 {
		s.Egress["exec"] = sorted(e.Exec.Network) // what hac exec --secrets adds to the agent's egress
	}
	s.Pins = Pins(l)
	slices.Sort(s.Local)
	s.Local = slices.Compact(s.Local)
	return s
}

// Pins flattens the exact versions, digests and commits of a lock.
func Pins(l *lock.Lock) map[string]string {
	p := map[string]string{}
	if l == nil {
		return p
	}
	for a, pin := range l.Agents {
		p["agent:"+a] = pin.Package + "@" + pin.Version
	}
	for k, pin := range l.Images {
		p["image:"+k] = pin.Digest
		if k == "runtime" && pin.Context != "" {
			d := "@" + pin.Digest
			if pin.Digest == "" {
				d = " (not built)"
			}
			p["image:"+k] = pin.Image + d + " context=" + pin.Context
		}
	}
	for k, pin := range l.Skills {
		p["skill:"+k] = pin.Commit + " " + pin.SHA256
	}
	return p
}

// size returns the byte size of a file, or the total size of files under a directory.
func size(fsys fs.FS, p string) int {
	total := 0
	_ = fs.WalkDir(fsys, p, func(q string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += int(info.Size())
			}
		}
		return nil
	})
	return total
}

func sorted(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// flatten turns a snapshot into comparable key → value pairs.
func flatten(s Snapshot) map[string]string {
	m := map[string]string{}
	for k, v := range s.Agents {
		m["agent:"+k] = v
	}
	for k, v := range s.Models {
		m["model:"+k] = v
	}
	if s.Autonomy != "" {
		m["autonomy"] = s.Autonomy
	}
	for _, a := range s.Allow {
		m["allow:"+a] = ""
	}
	for _, d := range s.Deny {
		m["deny:"+d] = ""
	}
	for who, hosts := range s.Egress {
		for _, h := range hosts {
			m["egress:"+who+":"+h] = ""
		}
	}
	for _, h := range s.Registries {
		m["registry:"+h] = ""
	}
	for k, v := range s.MCP {
		m["mcp:"+k] = v
	}
	for k, vs := range s.MCPSecrets {
		for _, v := range vs {
			m["mcp-secret:"+k+":"+v] = ""
		}
	}
	for k, vs := range s.MCPMounts {
		for _, v := range vs {
			m["mcp-mount:"+k+":"+v] = ""
		}
	}
	for _, h := range s.Hooks {
		m["hook:"+h] = ""
	}
	for k, v := range s.Services {
		m["service:"+k] = v
	}
	for k, v := range s.ServiceData {
		m["service-data:"+k] = v
	}
	for _, g := range s.Generated {
		m["generated:"+g] = ""
	}
	for k, v := range s.AppEnv {
		m["app-env:"+k] = v
	}
	for _, k := range s.AgentEnv {
		m["agent-env:"+k] = ""
	}
	for _, k := range s.ExecSecrets {
		m["exec-secret:"+k] = ""
	}
	for _, c := range s.Context {
		m["context:"+c.Source] = strings.TrimSpace(c.Layer + " " + itoa(c.Tokens) + " tokens")
	}
	for k, v := range s.Files {
		m["file:"+k] = v
	}
	for k, v := range s.Pins {
		m["pin:"+k] = v
	}
	for k, v := range s.Auth {
		m["auth:"+k] = v
	}
	return m
}

// mcpSummary is the plan line of one server: its kind, source and, for packages, the pin.
func mcpSummary(name string, m spec.MCP, l *lock.Lock) string {
	switch m.Kind() {
	case "image":
		return "image " + m.Image
	case "command":
		return "command " + m.Command
	case "package":
		v := "package " + m.Package
		if l != nil {
			if pin, ok := l.Packages["mcp:"+name]; ok && pin.Package == m.Package {
				v += " (" + pin.Version + ")"
			}
		}
		return v
	case "url":
		return "url " + m.URL + " auth=" + m.AuthMode()
	}
	return ""
}

// sourceKind names where a secret comes from, never its value.
func sourceKind(s spec.SecretSource) string {
	switch {
	case s.Env != "":
		return "env"
	case s.File != "":
		return "file"
	case s.Keychain != nil:
		return "keychain"
	}
	return "missing"
}
