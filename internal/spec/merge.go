package spec

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"
)

// Layer names where a declaration element comes from.
type Layer string

const (
	LayerTeam  Layer = "team"
	LayerLocal Layer = "local"
)

// Violation is a broken layer or policy rule. Path is the field path in the declaration.
type Violation struct {
	Rule string
	Path string
	Msg  string
}

func (v Violation) String() string { return fmt.Sprintf("%s: %s: %s", v.Path, v.Rule, v.Msg) }

// Resolved is the merged view of the team and personal layers.
type Resolved struct {
	Team, Local *Harness // Local may be nil
	Expanded    Expanded // team entries first, then local
	// Origin keys: "mcp.<name>", "skill:<path>", "instruction:<path>", "allow:<rule>",
	// "deny:<rule>", "hook:<match>:<run>", "model.<agent>", "autonomy".
	Origin    map[string]Layer
	Effective Harness
	Warnings  []string
}

// Merge combines the team layer with the optional additive-only personal layer (spec §5.3).
func Merge(team, local *LoadResult) (*Resolved, []Violation) {
	var vs []Violation
	add := func(rule, path, msg string) { vs = append(vs, Violation{Rule: rule, Path: path, Msg: msg}) }

	t := team.Harness
	if t.Autonomy != "" {
		add("team.field", "autonomy", "autonomy is personal; set it in harness.local.yaml")
	}
	if len(t.Secrets) > 0 {
		add("team.field", "secrets", "secret sources are personal; set them in harness.local.yaml")
	}

	if len(t.Auth) > 0 {
		add("team.field", "auth", "auth is personal; set it in harness.local.yaml")
	}

	r := &Resolved{Team: t, Origin: map[string]Layer{}}
	e := clone(t)
	e.Autonomy, e.Secrets, e.Auth = "", nil, nil
	r.Warnings = append(r.Warnings, team.Warnings...)
	r.Expanded.Instructions = slices.Clone(team.Expanded.Instructions)
	r.Expanded.Skills = slices.Clone(team.Expanded.Skills)
	mark(r, LayerTeam, &e, team.Expanded)

	if local != nil {
		l := local.Harness
		r.Local = l
		r.Warnings = append(r.Warnings, local.Warnings...)
		if len(l.Network.Egress) > 0 {
			add("local.egress", "network.egress", "personal layer cannot widen agent egress")
		}
		if len(l.Network.Registries) > 0 {
			add("local.egress", "network.registries", "personal layer cannot add registries")
		}
		if len(l.Agents) > 0 {
			add("local.field", "agents", "agents are set by the team layer")
		}
		if l.Runtime != (Runtime{}) {
			add("local.field", "runtime", "runtime is set by the team layer")
		}
		if len(l.Volumes) > 0 {
			add("local.field", "volumes", "volumes are set by the team layer")
		}
		if len(l.AuthPolicy) > 0 {
			add("local.field", "auth_policy", "auth_policy is set by the team layer")
		}
		for f, set := range map[string]bool{"services": len(l.Services) > 0, "generated": len(l.Generated) > 0,
			"app_env": len(l.AppEnv) > 0, "agent_env": len(l.AgentEnv) > 0, "exec": len(l.Exec.Secrets)+len(l.Exec.Network) > 0} {
			if set {
				add("local.field", f, f+" is team-only; change it through a team request")
			}
		}
		if len(l.Workspace.Seed) > 0 {
			add("local.field", "workspace", "workspace is team-only; change it through a team request")
		}
		teamSecrets := map[string]bool{}
		for _, m := range t.MCP {
			for _, sec := range m.Secrets {
				teamSecrets[sec] = true
			}
		}
		for _, name := range sortedKeys(l.MCP) {
			if _, ok := t.MCP[name]; ok {
				add("local.override", "mcp."+name, "personal layer cannot override a team MCP server")
				continue
			}
			if e.MCP == nil {
				e.MCP = map[string]MCP{}
			}
			m := l.MCP[name]
			for _, sec := range m.Secrets {
				if !teamSecrets[sec] {
					add("local.secret", "mcp."+name+".secrets", fmt.Sprintf("%s is not declared by any team MCP server", sec))
				}
			}
			for _, mt := range m.Mounts {
				if mt != "workspace:ro" {
					add("local.mount", "mcp."+name+".mounts", fmt.Sprintf("%q: personal MCP servers may only mount workspace:ro", mt))
				}
			}
			e.MCP[name] = m
			r.Origin["mcp."+name] = LayerLocal
		}
		teamSkill := map[string]bool{}
		for _, p := range team.Expanded.Skills {
			if !IsRemote(p) {
				teamSkill[path.Base(p)] = true
			}
		}
		for _, p := range local.Expanded.Skills {
			if !IsRemote(p) && teamSkill[path.Base(p)] {
				add("local.override", "skills", fmt.Sprintf("%s: a team skill with this name exists", p))
			}
		}
		for _, a := range l.Permissions.Allow {
			if !allowsOwnMCP(a, l.MCP, t.MCP) {
				add("local.allow", "permissions.allow", fmt.Sprintf("%q: personal layer may only allow tools of its own MCP servers", a))
				continue
			}
			e.Permissions.Allow = append(e.Permissions.Allow, a)
			r.Origin["allow:"+a] = LayerLocal
		}
		for _, d := range l.Permissions.Deny {
			e.Permissions.Deny = append(e.Permissions.Deny, d)
			r.Origin["deny:"+d] = LayerLocal
		}
		for _, h := range l.Hooks.PreTool {
			e.Hooks.PreTool = append(e.Hooks.PreTool, h)
			r.Origin["hook:"+h.Match+":"+h.Run] = LayerLocal
		}
		for _, k := range sortedKeys(l.Model) {
			if e.Model == nil {
				e.Model = map[string]string{}
			}
			e.Model[k] = l.Model[k]
			r.Origin["model."+k] = LayerLocal
		}
		for _, p := range local.Expanded.Instructions {
			r.Expanded.Instructions = append(r.Expanded.Instructions, p)
			r.Origin["instruction:"+p] = LayerLocal
		}
		for _, p := range local.Expanded.Skills {
			if r.Origin["skill:"+p] == LayerTeam {
				add("local.override", "skills", fmt.Sprintf("%s is already declared by the team layer", p))
				continue
			}
			r.Expanded.Skills = append(r.Expanded.Skills, p)
			r.Origin["skill:"+p] = LayerLocal
		}
		e.Instructions = append(e.Instructions, l.Instructions...)
		e.Skills = append(e.Skills, l.Skills...)
		e.Secrets = l.Secrets
		e.Auth = maps.Clone(l.Auth)
		for a := range l.Auth {
			r.Origin["auth."+a] = LayerLocal
		}
		if l.Autonomy != "" {
			e.Autonomy = l.Autonomy
			r.Origin["autonomy"] = LayerLocal
		}
	}
	switch e.Autonomy {
	case "":
		e.Autonomy = "auto"
	case "auto", "prompt":
	default:
		add("autonomy.value", "autonomy", fmt.Sprintf("%q: want auto or prompt", e.Autonomy))
	}
	r.Effective = e
	sort.SliceStable(vs, func(i, j int) bool { return vs[i].Path < vs[j].Path })
	return r, vs
}

func allowsOwnMCP(rule string, local, team map[string]MCP) bool {
	rest, ok := strings.CutPrefix(rule, "mcp__")
	if !ok {
		return false
	}
	name, _, _ := strings.Cut(rest, "__")
	_, own := local[name]
	_, teams := team[name]
	return own && !teams
}

func mark(r *Resolved, layer Layer, h *Harness, ex Expanded) {
	for name := range h.MCP {
		r.Origin["mcp."+name] = layer
	}
	for _, a := range h.Permissions.Allow {
		r.Origin["allow:"+a] = layer
	}
	for _, d := range h.Permissions.Deny {
		r.Origin["deny:"+d] = layer
	}
	for _, hr := range h.Hooks.PreTool {
		r.Origin["hook:"+hr.Match+":"+hr.Run] = layer
	}
	for k := range h.Model {
		r.Origin["model."+k] = layer
	}
	for _, p := range ex.Instructions {
		r.Origin["instruction:"+p] = layer
	}
	for _, p := range ex.Skills {
		r.Origin["skill:"+p] = layer
	}
}

func clone(h *Harness) Harness {
	c := *h
	c.Agents = maps.Clone(h.Agents)
	c.Instructions = slices.Clone(h.Instructions)
	c.Skills = slices.Clone(h.Skills)
	c.MCP = maps.Clone(h.MCP)
	c.Hooks.PreTool = slices.Clone(h.Hooks.PreTool)
	c.Permissions.Allow = slices.Clone(h.Permissions.Allow)
	c.Permissions.Deny = slices.Clone(h.Permissions.Deny)
	c.Network.Egress = slices.Clone(h.Network.Egress)
	c.Network.Registries = slices.Clone(h.Network.Registries)
	c.Model = maps.Clone(h.Model)
	c.Volumes = slices.Clone(h.Volumes)
	c.Secrets = maps.Clone(h.Secrets)
	c.Auth = maps.Clone(h.Auth)
	c.AuthPolicy = maps.Clone(h.AuthPolicy)
	c.Services = maps.Clone(h.Services)
	c.Generated = slices.Clone(h.Generated)
	c.AppEnv = maps.Clone(h.AppEnv)
	c.AgentEnv = slices.Clone(h.AgentEnv)
	c.Exec = Exec{Secrets: slices.Clone(h.Exec.Secrets), Network: slices.Clone(h.Exec.Network)}
	return c
}
