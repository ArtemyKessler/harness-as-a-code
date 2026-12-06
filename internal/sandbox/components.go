package sandbox

import (
	"cmp"
	"fmt"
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
		var nw []string
		if p := e.MCP[n].Network; p != nil {
			nw = *p
		}
		c, err := component("mcp-"+svc, nw)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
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
	for a, c := range auth.Effective(e) {
		for _, h := range auth.Hosts(a, c.Method) {
			if !seen[h+":443"] {
				seen[h+":443"] = true
				out = append(out, h)
			}
		}
	}
	return out
}
