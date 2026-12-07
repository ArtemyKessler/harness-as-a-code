package policy

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func resolveLayers(t *testing.T, team, local string) (*spec.Resolved, []spec.Violation) {
	t.Helper()
	fsys := fstest.MapFS{"harness.yaml": {Data: []byte(team)}}
	if local != "" {
		fsys["harness.local.yaml"] = &fstest.MapFile{Data: []byte(local)}
	}
	r, vs, err := Resolve(fsys)
	if err != nil {
		t.Fatal(err)
	}
	return r, vs
}

func hasRule(vs []spec.Violation, rule, path string) bool {
	for _, v := range vs {
		if v.Rule == rule && v.Path == path {
			return true
		}
	}
	return false
}

func TestMCPKindRules(t *testing.T) {
	const head = "version: 1\nmcp:\n"
	for name, c := range map[string]struct{ team, local, rule, path string }{
		"bad package":       {head + "  x: { package: \"cargo:x\", network: [] }\n", "", "mcp.package", "mcp.x.package"},
		"http url":          {head + "  x: { url: \"http://x.test/mcp\", network: [] }\n", "", "mcp.url", "mcp.x.url"},
		"headers no header": {head + "  x: { url: \"https://x.test/mcp\", headers: { A: b }, network: [] }\n", "", "mcp.auth", "mcp.x.headers"},
		"missing secret":    {head + "  x: { url: \"https://x.test/mcp\", auth: header, headers: { Authorization: \"Bearer ${MISSING}\" }, network: [] }\n", "", "mcp.auth", "mcp.x.headers"},
		"bogus auth":        {head + "  x: { url: \"https://x.test/mcp\", auth: bogus, network: [] }\n", "", "mcp.auth", "mcp.x.auth"},
		"auth on package":   {head + "  x: { package: \"npm:x@^1\", auth: oauth, network: [] }\n", "", "mcp.auth", "mcp.x.auth"},
		"env secret name":   {head + "  x: { package: \"npm:x@^1\", env: { API_KEY: x }, network: [] }\n", "", "mcp.env-secret", "mcp.x.env"},
		"env overlaps":      {head + "  x: { package: \"npm:x@^1\", env: { MODE: x }, secrets: [MODE], network: [] }\n", "", "mcp.env-secret", "mcp.x.env"},
		"args on url":       {head + "  x: { url: \"https://x.test/mcp\", args: [a], network: [] }\n", "", "mcp.kind", "mcp.x"},
		"bin on image":      {head + "  x: { image: \"a@sha256:1\", bin: y, network: [] }\n", "", "mcp.kind", "mcp.x"},
		"env interpolates":  {head + "  x: { package: \"npm:x@^1\", env: { GH: \"${GITHUB_TOKEN}\" }, network: [] }\n", "", "mcp.env-secret", "mcp.x.env"},
		"url userinfo":      {head + "  x: { url: \"https://u:p@x.test/mcp\", network: [] }\n", "", "mcp.url", "mcp.x.url"},
		"literal auth":      {head + "  x: { url: \"https://x.test/mcp\", auth: header, headers: { Authorization: \"Bearer ghp_abc\" }, network: [] }\n", "", "mcp.auth", "mcp.x.headers"},
		"personal oauth":    {"version: 1\n", head + "  x: { url: \"https://x.test/mcp\", auth: oauth, network: [] }\n", "local.egress", "mcp.x.auth"},
		"personal unpinned": {"version: 1\n", head + "  x: { package: \"npm:x@^1\", network: [] }\n", "local.unpinned", "mcp.x.package"},
	} {
		_, vs := resolveLayers(t, c.team, c.local)
		if !hasRule(vs, c.rule, c.path) {
			t.Errorf("%s: want %s at %s, got %v", name, c.rule, c.path, vs)
		}
	}
}

func TestMCPKindRulesValid(t *testing.T) {
	team := "version: 1\nmcp:\n" +
		"  a: { package: \"npm:x@^1\", args: [--a], env: { MODE: x }, secrets: [TOKEN], network: [] }\n" +
		"  b: { url: \"https://x.test/mcp\", auth: header, headers: { Authorization: \"Bearer ${TOKEN}\" }, secrets: [TOKEN], network: [] }\n" +
		"  c: { url: \"https://y.test/mcp\", auth: oauth, network: [] }\n"
	local := "version: 1\nmcp:\n  d: { package: \"pypi:y==1.0\", network: [] }\n"
	if _, vs := resolveLayers(t, team, local); len(vs) != 0 {
		t.Fatal(vs)
	}
}

func TestCatalogWarning(t *testing.T) {
	r, _ := resolveLayers(t, "version: 1\nmcp:\n  github: { package: \"npm:@modelcontextprotocol/server-github@*\", network: [] }\n", "")
	want := "mcp.github: no network declared; catalog suggests api.github.com"
	for _, w := range r.Warnings {
		if strings.Contains(w, want) {
			return
		}
	}
	t.Fatalf("warnings %v", r.Warnings)
}
