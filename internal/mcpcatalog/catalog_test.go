package mcpcatalog

import (
	"slices"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestCatalogGitHub(t *testing.T) {
	e, ok := ForPackage("npm", "@modelcontextprotocol/server-github")
	if !ok || !slices.Contains(e.Hosts, "api.github.com") || !slices.Contains(e.Secrets, "GITHUB_PERSONAL_ACCESS_TOKEN") {
		t.Fatalf("%+v %v", e, ok)
	}
}

func TestCatalogURLHost(t *testing.T) {
	e, ok := ForURL("https://mcp.linear.app/mcp")
	if !ok || e.Auth != spec.AuthOAuth {
		t.Fatalf("%+v %v", e, ok)
	}
	if _, ok := ForURL("https://unknown.example/mcp"); ok {
		t.Fatal("unknown host matched")
	}
}

func TestCatalogForMCP(t *testing.T) {
	if e, ok := ForMCP(spec.MCP{Package: "npm:@modelcontextprotocol/server-github@^2025"}); !ok || e.Key != "npm:@modelcontextprotocol/server-github" {
		t.Fatalf("%+v %v", e, ok)
	}
	if _, ok := ForMCP(spec.MCP{Image: "x@sha256:1"}); ok {
		t.Fatal("image matched")
	}
}

func TestCatalogEntriesValid(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range entries {
		if seen[e.Key] {
			t.Errorf("duplicate key %s", e.Key)
		}
		seen[e.Key] = true
		for _, h := range e.Hosts {
			if _, err := spec.ParseDest(h); err != nil {
				t.Errorf("%s: %v", e.Key, err)
			}
		}
		if e.Auth != "" && e.Auth != spec.AuthHeader && e.Auth != spec.AuthOAuth {
			t.Errorf("%s: auth %q", e.Key, e.Auth)
		}
	}
	if len(entries) < 12 {
		t.Errorf("%d entries", len(entries))
	}
}
