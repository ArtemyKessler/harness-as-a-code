package sandbox

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strconv"

	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Component is one container with its own egress allowlist.
type Component struct {
	Service    string      // "agent" | "mcp-<name>"
	Egress     []spec.Dest // sorted by Host, Port
	Registries []string    // agent only; port 443, read-only
}

// TCP returns the destinations reachable as plain TCP.
func (c Component) TCP() []spec.Dest {
	var out []spec.Dest
	for _, d := range c.Egress {
		if d.TCP {
			out = append(out, d)
		}
	}
	return out
}

// Components lists the agent first, then MCP servers by name.
func Components(r *spec.Resolved) ([]Component, error) {
	e := r.Effective
	agent, err := component("agent", agentEgress(e))
	if err != nil {
		return nil, err
	}
	for _, h := range e.Network.Registries {
		d, err := spec.ParseDest(h)
		if err != nil {
			return nil, err
		}
		agent.Registries = append(agent.Registries, d.Host)
	}
	slices.Sort(agent.Registries)
	out := []Component{agent}
	names := make([]string, 0, len(e.MCP))
	for n := range e.MCP {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		svc, err := spec.MCPServiceName(n)
		if err != nil {
			return nil, err
		}
		m := e.MCP[n]
		if m.Kind() == "url" && m.AuthMode() == spec.AuthOAuth {
			continue // the agent connects itself (agentEgress)
		}
		var nw []string
		if m.Kind() == "url" {
			h, err := URLDest(m.URL)
			if err != nil {
				return nil, fmt.Errorf("mcp.%s.url: %w", n, err)
			}
			nw = append(nw, h)
		}
		if p := m.Network; p != nil {
			nw = append(nw, *p...)
		}
		c, err := component("mcp-"+svc, nw)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(e.Exec.Secrets) > 0 {
		c, err := component(ExecService, ExecEgress(e))
		if err != nil {
			return nil, fmt.Errorf("exec.network: %w", err)
		}
		out = append(out, c)
	}
	return out, nil
}

// ExecEgress is the egress of hac exec --secrets: the agent's plus exec.network (dev services design §5).
func ExecEgress(e spec.Harness) []string {
	out := agentEgress(e)
	seen := map[string]bool{}
	for _, s := range out {
		if d, err := spec.ParseDest(s); err == nil {
			seen[d.Host+":"+strconv.Itoa(d.Port)] = true
		}
	}
	for _, s := range e.Exec.Network {
		if d, err := spec.ParseDest(s); err == nil && !seen[d.Host+":"+strconv.Itoa(d.Port)] {
			seen[d.Host+":"+strconv.Itoa(d.Port)] = true
			out = append(out, s)
		}
	}
	return out
}

func component(svc string, entries []string) (Component, error) {
	c := Component{Service: svc}
	ports := map[int]bool{}
	for _, s := range entries {
		d, err := spec.ParseDest(s)
		if err != nil {
			return c, err
		}
		if d.TCP {
			if ports[d.Port] {
				return c, fmt.Errorf("tcp port %d used twice in %s", d.Port, svc)
			}
			ports[d.Port] = true
		}
		c.Egress = append(c.Egress, d)
	}
	slices.SortFunc(c.Egress, func(a, b spec.Dest) int {
		return cmp.Or(cmp.Compare(a.Host, b.Host), cmp.Compare(a.Port, b.Port))
	})
	return c, nil
}

// agentEgress is the team egress plus the login hosts of each agent's sign-in method
// (agent login design §5.4), without duplicates.
func agentEgress(e spec.Harness) []string {
	out := slices.Clone(e.Network.Egress)
	seen := map[string]bool{}
	for _, s := range out {
		if d, err := spec.ParseDest(s); err == nil {
			seen[d.Host+":"+strconv.Itoa(d.Port)] = true
		}
	}
	add := func(s string) {
		if d, err := spec.ParseDest(s); err == nil {
			k := d.Host + ":" + strconv.Itoa(d.Port)
			if !seen[k] {
				seen[k] = true
				out = append(out, s)
			}
		}
	}
	for a, c := range auth.Effective(e) {
		for _, h := range auth.Hosts(a, c.Method) {
			add(h)
		}
	}
	// remote OAuth servers: the agent is the OAuth client and connects itself (import design §4.2)
	for _, n := range OAuthMCPs(e) {
		m := e.MCP[n]
		if h, err := URLDest(m.URL); err == nil {
			add(h)
		}
		if m.Network != nil {
			for _, h := range *m.Network {
				add(h)
			}
		}
	}
	return out
}

// OAuthMCPs lists the remote servers with auth: oauth, sorted.
func OAuthMCPs(e spec.Harness) []string {
	var out []string
	for n, m := range e.MCP {
		if m.Kind() == "url" && m.AuthMode() == spec.AuthOAuth {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// URLDest is the egress entry ("host" or "host:port") of an https URL.
func URLDest(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", fmt.Errorf("%q is not an https URL", raw)
	}
	if p := u.Port(); p != "" && p != "443" {
		return u.Hostname() + ":" + p, nil
	}
	return u.Hostname(), nil
}
