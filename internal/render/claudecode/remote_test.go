package claudecode

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/rendertest"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestRenderRemoteMCP(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "minimal"))
	r.Effective.MCP = map[string]spec.MCP{
		"linear": {URL: "https://mcp.linear.app/mcp", Auth: "oauth"},
		"relay":  {URL: "https://r.test/mcp", Auth: "header", Headers: map[string]string{"A": "${T}"}},
		"pkg":    {Package: "npm:x@^1"},
	}
	files, _, err := Render(r, fsys)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]struct{ Type, URL string } `json:"mcpServers"`
	}
	if err := json.Unmarshal(files[ManagedDir+"/managed-mcp.json"], &doc); err != nil {
		t.Fatal(err)
	}
	if s := doc.MCPServers["linear"]; s.Type != "http" || s.URL != "https://mcp.linear.app/mcp" {
		t.Errorf("linear %+v", s)
	}
	if s := doc.MCPServers["relay"]; s.URL != render.MCPURL("relay") {
		t.Errorf("relay %+v", s)
	}
	if s := doc.MCPServers["pkg"]; s.URL != render.MCPURL("pkg") {
		t.Errorf("pkg %+v", s)
	}
}
