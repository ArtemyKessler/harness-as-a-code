package spec

import (
	"strings"
	"testing"
)

func TestParsePackage(t *testing.T) {
	for in, want := range map[string]Package{
		"npm:@modelcontextprotocol/server-github@^2025.4": {"npm", "@modelcontextprotocol/server-github", "^2025.4"},
		"npm:left-pad":                    {"npm", "left-pad", ""},
		"pypi:mcp-server-fetch==2025.4.7": {"pypi", "mcp-server-fetch", "==2025.4.7"},
		"pypi:mcp-server-fetch>=1,<2":     {"pypi", "mcp-server-fetch", ">=1,<2"},
		"pypi:mcp-server-fetch":           {"pypi", "mcp-server-fetch", ""},
	} {
		got, err := ParsePackage(in)
		if err != nil || got != want {
			t.Errorf("ParsePackage(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"cargo:x", "npm:", "npm:@scope", "pypi:", "left-pad", "npm:x@", "pypi:==1"} {
		if _, err := ParsePackage(in); err == nil {
			t.Errorf("ParsePackage(%q): want error", in)
		}
	}
}

func TestPackageExact(t *testing.T) {
	for in, want := range map[string]bool{
		"npm:x@1.2.3": true, "npm:x@^1": false, "npm:x": false, "npm:x@1.x": false,
		"pypi:x==1.2": true, "pypi:x==1.*": false, "pypi:x>=1": false, "pypi:x": false,
	} {
		p, err := ParsePackage(in)
		if err != nil {
			t.Fatal(err)
		}
		if p.Exact() != want {
			t.Errorf("%s: Exact() = %v", in, !want)
		}
	}
}

func TestLoadMCPKind(t *testing.T) {
	files := baseFiles("version: 1\nmcp:\n  x: { image: a@sha256:1, url: https://a.test/mcp }\n")
	if _, err := Load(repoFS(files), "harness.yaml"); err == nil || !strings.Contains(err.Error(), "exactly one of image, command, package or url") {
		t.Fatalf("err = %v", err)
	}
	files = baseFiles("version: 1\nmcp:\n  x: { url: https://a.test/mcp, auth: oauth }\n  p: { package: \"npm:x@^1\", args: [a], env: { A: b }, bin: x }\n")
	res, err := Load(repoFS(files), "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if k := res.Harness.MCP["x"].Kind(); k != "url" {
		t.Errorf("Kind = %q", k)
	}
	p := res.Harness.MCP["p"]
	if p.Kind() != "package" || p.Args[0] != "a" || p.Env["A"] != "b" || p.Bin != "x" {
		t.Errorf("p = %+v", p)
	}
}
