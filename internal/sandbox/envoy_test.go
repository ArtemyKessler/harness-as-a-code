package sandbox

import (
	"strings"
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

func TestEnvoyRegistryMethods(t *testing.T) {
	var doc map[string]any
	if err := yaml.Unmarshal(Envoy(agentComp), &doc); err != nil {
		t.Fatal(err)
	}
	var mitm map[string]any
	for _, l := range dig(doc, "static_resources", "listeners").([]any) {
		if l.(map[string]any)["name"] == "registry-mitm" {
			mitm = l.(map[string]any)
		}
	}
	if mitm == nil {
		t.Fatal("no registry-mitm listener")
	}
	chains := mitm["filter_chains"].([]any)
	if len(chains) != 1 {
		t.Fatalf("want one chain per registry, got %d", len(chains))
	}
	ch := chains[0].(map[string]any)
	if sn := dig(ch, "filter_chain_match", "server_names").([]any); sn[0] != "registry.npmjs.org" {
		t.Fatal(sn)
	}
	routes := dig(ch["filters"].([]any)[0], "typed_config", "route_config", "virtual_hosts").([]any)[0].(map[string]any)["routes"].([]any)
	var upstream int
	for _, r := range routes {
		r := r.(map[string]any)
		if rt, ok := r["route"]; ok {
			upstream++
			if rt.(map[string]any)["cluster"] != "upstream-registry.npmjs.org" {
				t.Fatal(rt)
			}
			h := r["match"].(map[string]any)["headers"].([]any)[0].(map[string]any)
			if h["name"] != ":method" || dig(h, "string_match", "safe_regex", "regex") != "GET|HEAD" {
				t.Fatalf("route not limited to GET|HEAD: %v", h)
			}
		} else if r["direct_response"].(map[string]any)["status"] != 403 {
			t.Fatal(r)
		}
	}
	if upstream != 1 {
		t.Fatalf("want exactly one upstream route, got %d", upstream)
	}
}

func TestEnvoyPlainHTTPRefused(t *testing.T) {
	var doc map[string]any
	if err := yaml.Unmarshal(Envoy(agentComp), &doc); err != nil {
		t.Fatal(err)
	}
	hcm := dig(doc, "static_resources", "listeners").([]any)[0].(map[string]any)["filter_chains"].([]any)[0].(map[string]any)["filters"].([]any)[0]
	for _, vh := range dig(hcm, "typed_config", "route_config", "virtual_hosts").([]any) {
		v := vh.(map[string]any)
		ok := false
		for _, r := range v["routes"].([]any) {
			r := r.(map[string]any)
			if mt := r["match"].(map[string]any); mt["prefix"] == "/" && r["direct_response"] != nil {
				ok = true
			}
		}
		if !ok {
			t.Errorf("vhost %v accepts plain HTTP", v["domains"])
		}
	}
	mappers := dig(hcm, "typed_config", "local_reply_config", "mappers").([]any)
	f := dig(mappers[0], "filter", "and_filter", "filters").([]any)
	if dig(f[0], "status_code_filter", "comparison", "value", "default_value") != 403 ||
		dig(f[1], "header_filter", "header", "string_match", "exact") != "CONNECT" {
		t.Fatalf("403 body mapper must apply to refused CONNECT only: %v", f)
	}
}

// Final review I5: the agent controls the authority; logs and 403 bodies cap it.
func TestEnvoyAuthorityCapped(t *testing.T) {
	for _, b := range [][]byte{Envoy(agentComp), Envoy(mcpComp)} {
		s := string(b)
		if strings.Contains(s, "%REQ(:AUTHORITY)%") || !strings.Contains(s, "%REQ(:AUTHORITY):256%") {
			t.Fatalf("uncapped authority:\n%s", s)
		}
	}
}
