package sandbox

import (
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var agentComp = Component{Service: "agent",
	Egress:     []spec.Dest{{Host: "*.openai.com", Port: 443}, {Host: "api.anthropic.com", Port: 443}, {Host: "git.internal", Port: 2222, TCP: true}},
	Registries: []string{"registry.npmjs.org"}}
var mcpComp = Component{Service: "mcp-db", Egress: []spec.Dest{{Host: "db.internal", Port: 5432, TCP: true}}}

func TestEnvoyGolden(t *testing.T) {
	golden(t, "envoy-agent.golden.yaml", Envoy(agentComp))
	golden(t, "envoy-mcp.golden.yaml", Envoy(mcpComp))
	golden(t, "envoy-relay-mcp.golden.yaml", EnvoyRelay(mcpComp))
	if EnvoyRelay(Component{Service: "mcp-x"}) != nil {
		t.Fatal("no TCP destinations: relay must be nil")
	}
}

// vhosts returns the connect listener's virtual hosts: domain → cluster (or "403").
func vhosts(t *testing.T, b []byte) map[string]string {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, l := range dig(doc, "static_resources", "listeners").([]any) {
		if l.(map[string]any)["name"] != "connect" {
			continue
		}
		hcm := l.(map[string]any)["filter_chains"].([]any)[0].(map[string]any)["filters"].([]any)[0]
		for _, vh := range dig(hcm, "typed_config", "route_config", "virtual_hosts").([]any) {
			v := vh.(map[string]any)
			for _, r := range v["routes"].([]any) {
				r := r.(map[string]any)
				target := "403"
				if rt, ok := r["route"]; ok {
					target = rt.(map[string]any)["cluster"].(string)
				}
				for _, d := range v["domains"].([]any) {
					if _, seen := out[d.(string)]; !seen {
						out[d.(string)] = target
					}
				}
			}
		}
	}
	return out
}

func dig(v any, keys ...string) any {
	for _, k := range keys {
		v = v.(map[string]any)[k]
	}
	return v
}

func TestEnvoyRegistryNeverDirect(t *testing.T) {
	vh := vhosts(t, Envoy(agentComp))
	if vh["registry.npmjs.org:443"] != "registry-mitm" {
		t.Fatalf("registry routed to %q", vh["registry.npmjs.org:443"])
	}
	if vh["api.anthropic.com:443"] != "dfp" || vh["git.internal:2222"] != "dfp" || vh["*"] != "403" {
		t.Fatalf("got %v", vh)
	}
}
