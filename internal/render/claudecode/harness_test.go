package claudecode

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/rendertest"
)

func TestRenderClaudeHarnessMCPAndHooks(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "minimal"))
	files, _, err := Render(r, fsys)
	if err != nil {
		t.Fatal(err)
	}
	var mcp struct {
		MCPServers map[string]mcpServer `json:"mcpServers"`
	}
	json.Unmarshal(files[ManagedDir+"/managed-mcp.json"], &mcp)
	if mcp.MCPServers["harness"].URL != "http://mcp-harness:8080/mcp" {
		t.Fatalf("%v", mcp)
	}
	var s settings
	json.Unmarshal(files[ManagedDir+"/managed-settings.json"], &s)
	pre := s.Hooks["PreToolUse"]
	if len(pre) < 2 || pre[0].Matcher != "Edit|Write|MultiEdit|NotebookEdit" || pre[0].Hooks[0].Command != render.ProtectCmd ||
		pre[1].Matcher != "*" || pre[1].Hooks[0].Command != render.AuditCmd {
		t.Fatalf("PreToolUse %+v", pre)
	}
	if end := s.Hooks["SessionEnd"]; len(end) != 1 || end[0].Hooks[0].Command != render.AuditCmd {
		t.Fatalf("SessionEnd %+v", end)
	}
}

func TestInstructionsStartWithHarnessRule(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "full"))
	files, _, _ := Render(r, fsys)
	md := string(files[ManagedDir+"/CLAUDE.md"])
	i := strings.Index(md, render.HarnessRule)
	if i < 0 || i > strings.Index(md, "<!-- source:") {
		t.Fatalf("harness rule must precede declared instructions:\n%s", md)
	}
}
