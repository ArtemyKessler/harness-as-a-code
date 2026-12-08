package policy

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var (
	serviceName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	upperEnv    = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	genName     = regexp.MustCompile(`^[a-z0-9_]+$`)
)

// reservedServiceNames are hac's own compose services; reservedServicePrefixes its name spaces.
var (
	reservedServiceNames    = []string{"agent", "exec", "ssh-relay"}
	reservedServicePrefixes = []string{"mcp-", "egress-", "tcp-", "svc-"}
	reservedEnv             = []string{"NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "SSL_CERT_FILE", "PIP_CERT",
		"CARGO_HTTP_CAINFO", "HOME", "PATH", "USER", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"}
)

// ReservedEnv reports whether hac sets name itself in the agent and exec containers.
func ReservedEnv(name string) bool {
	u := strings.ToUpper(name)
	return strings.HasPrefix(u, "HAC_") || strings.HasPrefix(u, "GIT_") || slices.Contains(reservedEnv, u)
}

// sandboxPorts are taken inside the agent container.
var sandboxPorts = []int{2222}

// checkDevEnv checks services, generated, app_env, agent_env and exec (dev services design §7).
func checkDevEnv(e spec.Harness) []spec.Violation {
	var vs []spec.Violation
	add := func(rule, p, msg string) { vs = append(vs, spec.Violation{Rule: rule, Path: p, Msg: msg}) }

	gen := map[string]bool{}
	for _, g := range e.Generated {
		if !genName.MatchString(g) {
			add("gen.name", "generated", fmt.Sprintf("%q: use lower case letters, digits and _", g))
		}
		gen[g] = true
	}
	tmpl := func(p, v string) {
		for _, m := range spec.GenRef.FindAllStringSubmatch(v, -1) {
			if !gen[m[1]] {
				add("gen.ref", p, fmt.Sprintf("${gen.%s} is not in generated", m[1]))
			}
		}
		if strings.Contains(spec.GenRef.ReplaceAllString(v, ""), "$") {
			add("gen.dollar", p, "only ${gen.<name>} may use $ here")
		}
		if SecretLiteral(v) {
			add("env.secret-literal", p, "the value looks like a real credential: use agent_env or exec.secrets")
		}
	}

	forwards := map[int]string{}
	for _, n := range sortedKeys(e.Services) {
		s, f := e.Services[n], "services."+n
		if !serviceName.MatchString(n) || slices.Contains(reservedServiceNames, n) ||
			slices.ContainsFunc(reservedServicePrefixes, func(p string) bool { return strings.HasPrefix(n, p) }) {
			add("service.name", f, fmt.Sprintf("%q: use [a-z][a-z0-9-]*, not a name hac uses itself", n))
		}
		if strings.TrimSpace(s.Image) == "" {
			add("service.image", f+".image", "image is required")
		}
		if s.Data != "" && (!path.IsAbs(s.Data) || path.Clean(s.Data) == "/") {
			add("service.path", f+".data", "data must be an absolute directory in the container")
		}
		for _, fw := range s.Forward {
			p, err := spec.ParseForward(fw)
			switch {
			case err != nil:
				add("service.forward", f+".forward", err.Error())
			case slices.Contains(sandboxPorts, p.Local):
				add("service.forward", f+".forward", fmt.Sprintf("local port %d is used by hac", p.Local))
			case forwards[p.Local] != "":
				add("service.forward", f+".forward", fmt.Sprintf("local port %d is already forwarded by %s", p.Local, forwards[p.Local]))
			default:
				forwards[p.Local] = n
			}
		}
		for _, k := range sortedKeys(s.Env) {
			tmpl(f+".env."+k, s.Env[k])
		}
	}

	owner := map[string]string{}
	name := func(p, k string) {
		if !upperEnv.MatchString(k) {
			add("env.name", p, fmt.Sprintf("%q: use [A-Z_][A-Z0-9_]*", k))
		}
		if ReservedEnv(k) {
			add("env.reserved", p, fmt.Sprintf("%s is set by hac", k))
		}
		if o, ok := owner[k]; ok && o != p {
			add("env.overlap", p, fmt.Sprintf("%s is also in %s", k, o))
		} else {
			owner[k] = p
		}
	}
	for _, k := range sortedKeys(e.AppEnv) {
		name("app_env", k)
		tmpl("app_env."+k, e.AppEnv[k])
	}
	mcpSecret := map[string]string{}
	for _, n := range sortedKeys(e.MCP) {
		for _, sec := range e.MCP[n].Secrets {
			mcpSecret[sec] = n
		}
	}
	for _, k := range e.AgentEnv {
		name("agent_env", k)
		// one personal secrets map: this name would hand the agent the MCP server's real credential
		if n, ok := mcpSecret[k]; ok {
			add("env.overlap", "agent_env", fmt.Sprintf("%s is a secret of MCP server %s: the agent would get its credential; use another name", k, n))
		}
	}
	for _, k := range e.Exec.Secrets {
		name("exec.secrets", k)
	}
	for _, h := range e.Exec.Network {
		if _, err := spec.ParseDest(h); err != nil {
			add("exec.network", "exec.network", err.Error())
		}
	}
	return vs
}
