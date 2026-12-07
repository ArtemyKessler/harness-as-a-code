package codex

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render/rendertest"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestRenderRemoteMCP(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "minimal"))
	r.Effective.MCP = map[string]spec.MCP{
		"linear": {URL: "https://mcp.linear.app/mcp", Auth: "oauth"},
		"relay":  {URL: "https://r.test/mcp", Auth: "header"},
	}
	files, _, err := Render(r, fsys)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"config.toml", "managed_config.toml"} {
		s := string(files[SystemDir+"/"+f])
		for _, w := range []string{"[mcp_servers.linear]\nurl = 'https://mcp.linear.app/mcp'", "[mcp_servers.relay]\nurl = 'http://mcp-relay:8080/mcp'", "mcp_oauth_credentials_store = 'file'"} {
			if !strings.Contains(s, w) {
				t.Errorf("%s: no %q in\n%s", f, w, s)
			}
		}
	}
	req := string(files[SystemDir+"/requirements.toml"])
	if !strings.Contains(req, "[mcp_servers.linear]\nidentity = {url = 'https://mcp.linear.app/mcp'}") {
		t.Errorf("requirements:\n%s", req)
	}
}
