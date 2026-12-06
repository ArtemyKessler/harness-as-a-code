package codex

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/rendertest"
)

func TestRenderCodexHarnessMCPAndHooks(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "minimal"))
	files, _, err := Render(r, fsys)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"config.toml", "managed_config.toml"} {
		if !strings.Contains(string(files[SystemDir+"/"+f]), "[mcp_servers.harness]\nurl = 'http://mcp-harness:8080/mcp'") {
			t.Errorf("%s:\n%s", f, files[SystemDir+"/"+f])
		}
	}
	if !strings.Contains(string(files[SystemDir+"/requirements.toml"]), "[mcp_servers.harness]") {
		t.Errorf("requirements:\n%s", files[SystemDir+"/requirements.toml"])
	}
	var h struct {
		Hooks map[string][]hookGroup `json:"hooks"`
	}
	json.Unmarshal(files[SystemDir+"/hooks.json"], &h)
	pre := h.Hooks["PreToolUse"]
	if len(pre) < 2 || pre[0].Hooks[0].Command != render.ProtectCmd || pre[1].Matcher != "*" || pre[1].Hooks[0].Command != render.AuditCmd {
		t.Fatalf("PreToolUse %+v", pre)
	}
	if end := h.Hooks["SessionEnd"]; len(end) != 1 || end[0].Hooks[0].Command != render.AuditCmd {
		t.Fatalf("SessionEnd %+v", end)
	}
	if !strings.HasPrefix(strings.SplitN(string(files[AgentsMD]), "\n", 3)[2], render.HarnessRule) {
		t.Fatalf("AGENTS.md must start with the harness rule:\n%s", files[AgentsMD])
	}
}

func TestHookRunUsesHostRepo(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "full"))
	files, _, err := Render(r, fsys)
	if err != nil {
		t.Fatal(err)
	}
	all := ""
	for _, b := range files {
		all += string(b)
	}
	if !strings.Contains(all, "/etc/hac/repo/harness/hooks/block-dangerous.sh") || strings.Contains(all, "/workspace/harness/hooks") {
		t.Fatal("hook commands must run the host's read-only copy")
	}
}

func TestHarnessRuleMentionsHostRemote(t *testing.T) {
	if !strings.Contains(render.HarnessRule, "`host`") || !strings.Contains(render.HarnessRule, "hac fetch") {
		t.Fatal(render.HarnessRule)
	}
}

func TestSyncHooksRendered(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "minimal"))
	files, _, _ := Render(r, fsys)
	var h struct {
		Hooks map[string][]hookGroup `json:"hooks"`
	}
	json.Unmarshal(files[SystemDir+"/hooks.json"], &h)
	for _, ev := range []string{"SessionStart", "UserPromptSubmit"} {
		if g := h.Hooks[ev]; len(g) != 1 || g[0].Hooks[0].Command != render.SyncCmd {
			t.Fatalf("%s %+v", ev, g)
		}
	}
	if len(h.Hooks["SessionEnd"]) != 1 || len(h.Hooks["PreToolUse"]) < 2 {
		t.Fatal("existing hooks lost")
	}
}
