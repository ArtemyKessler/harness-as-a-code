package policy

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/mcpcatalog"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var (
	placeholder = regexp.MustCompile(`\$\{([^}]*)\}`)
	secretEnv   = regexp.MustCompile(`(?i)(TOKEN|KEY|SECRET|PASSWORD)`)
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// mcpKindRules checks the package/url fields of one server (import design §4, §6).
func mcpKindRules(n string, m spec.MCP, local bool) []spec.Violation {
	var vs []spec.Violation
	add := func(rule, p, msg string) { vs = append(vs, spec.Violation{Rule: rule, Path: p, Msg: msg}) }
	f := "mcp." + n
	kind := m.Kind()
	if kind == "url" && (len(m.Args) > 0 || len(m.Env) > 0 || m.Bin != "" || len(m.Mounts) > 0) {
		add("mcp.kind", f, "args, env, bin and mounts do not apply to a remote url server")
	}
	if m.Bin != "" && kind != "package" {
		add("mcp.kind", f, "bin applies only to package servers")
	}
	if kind == "package" {
		p, err := spec.ParsePackage(m.Package)
		if err != nil {
			add("mcp.package", f+".package", err.Error())
		} else if local && !p.Exact() {
			add("local.unpinned", f+".package", "personal package servers are not locked: pin one version (npm:<name>@1.2.3 or pypi:<name>==1.2.3)")
		}
		if m.Bin != "" && strings.ContainsAny(m.Bin, "/\\ ") {
			add("mcp.package", f+".bin", "bin is an executable name, not a path")
		}
	}
	if kind != "url" {
		if m.Auth != "" {
			add("mcp.auth", f+".auth", "auth applies only to url servers")
		}
		if len(m.Headers) > 0 {
			add("mcp.auth", f+".headers", "headers apply only to url servers with auth: header")
		}
	} else {
		if !strings.HasPrefix(m.URL, "https://") || len(m.URL) <= len("https://") {
			add("mcp.url", f+".url", "remote MCP servers must use https://")
		} else if u, err := url.Parse(m.URL); err != nil || u.Hostname() == "" {
			add("mcp.url", f+".url", "not a valid https URL")
		} else if u.User != nil {
			add("mcp.url", f+".url", "credentials in the url end up in plain config: use auth: header with a secret")
		}
		switch m.AuthMode() {
		case spec.AuthNone, spec.AuthHeader:
		case spec.AuthOAuth:
			if local {
				add("local.egress", f+".auth", "auth: oauth widens the agent's egress: declare this server in harness.yaml")
			}
		default:
			add("mcp.auth", f+".auth", fmt.Sprintf("%q: want none, header or oauth", m.Auth))
		}
		if m.AuthMode() != spec.AuthHeader && len(m.Headers) > 0 {
			add("mcp.auth", f+".headers", "headers need auth: header")
		}
		if m.AuthMode() == spec.AuthHeader && len(m.Headers) == 0 {
			add("mcp.auth", f+".headers", "auth: header needs headers")
		}
		for _, h := range sortedKeys(m.Headers) {
			if credHeader.MatchString(h) && !placeholder.MatchString(m.Headers[h]) {
				add("mcp.auth", f+".headers", fmt.Sprintf("header %s holds a literal credential: put it in secrets and use ${NAME}", h))
			}
			for _, ph := range placeholder.FindAllStringSubmatch(m.Headers[h], -1) {
				if !slices.Contains(m.Secrets, ph[1]) {
					add("mcp.auth", f+".headers", fmt.Sprintf("header %s uses ${%s}, which is not in secrets", h, ph[1]))
				}
			}
		}
	}
	for _, k := range sortedKeys(m.Env) {
		switch {
		case !envName.MatchString(k):
			add("mcp.env-secret", f+".env", fmt.Sprintf("%q is not an environment variable name", k))
		case slices.Contains(m.Secrets, k):
			add("mcp.env-secret", f+".env", fmt.Sprintf("%s is also a secret: set it only in secrets", k))
		case strings.Contains(m.Env[k], "$"):
			add("mcp.env-secret", f+".env", fmt.Sprintf("%s: env values are literal, $ is not expanded: pass host values through secrets", k))
		case secretEnv.MatchString(k):
			add("mcp.env-secret", f+".env", fmt.Sprintf("%s looks like a secret: list it under secrets and give it a source in harness.local.yaml", k))
		}
	}
	return vs
}

// credHeader names headers that carry credentials and must come from a secret.
var credHeader = regexp.MustCompile(`(?i)^(authorization|proxy-authorization|cookie|.*-(token|key|secret))$`)

// catalogWarnings suggest hosts for known servers that declare no egress.
func catalogWarnings(e spec.Harness) []string {
	var out []string
	for _, n := range sortedKeys(e.MCP) {
		m := e.MCP[n]
		if m.Network != nil && len(*m.Network) > 0 {
			continue
		}
		if c, ok := mcpcatalog.ForMCP(m); ok && len(c.Hosts) > 0 {
			out = append(out, fmt.Sprintf("mcp.%s: no network declared; catalog suggests %s", n, strings.Join(c.Hosts, ", ")))
		}
	}
	return out
}
