//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 32. hac import on an existing project gives drafts that lock, validate and plan.
func TestImportThenUp(t *testing.T) {
	dir := filepath.Join(e.work, "import-repo")
	home := filepath.Join(e.work, "import-home")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(e.root, "e2e", "testdata", "import-repo"))); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", ".mcp.json", ".claude", ".codex", "harness"}} {
		if err := run(dir, "git", args...); err != nil {
			t.Fatal(err)
		}
	}
	if e.cred != nil {
		if err := run(e.work, "chown", "-R", "1000:1000", dir, home); err != nil {
			t.Fatal(err)
		}
	}
	hacIn := func(args ...string) (int, string, string) {
		return e.cmd(e.bin, append([]string{"-C", dir}, args...)...)
	}
	code, out, errOut := hacIn("import", "--home", home, "--non-interactive")
	if code != 0 {
		t.Fatalf("import: %d\n%s%s", code, out, errOut)
	}
	team, _ := os.ReadFile(filepath.Join(dir, "harness.yaml"))
	for _, s := range []string{"npm:@modelcontextprotocol/server-everything@2", "./harness/tools/tools-mcp", "https://mcp.example.com/mcp", "pre_tool"} {
		if !strings.Contains(string(team), s) {
			t.Errorf("harness.yaml misses %q:\n%s", s, team)
		}
	}
	for _, args := range [][]string{{"lock"}, {"validate"}, {"plan"}} {
		if code, out, errOut := hacIn(args...); code != 0 {
			t.Fatalf("hac %s: %d\n%s%s", args[0], code, out, errOut)
		}
	}
	rep, _ := os.ReadFile(filepath.Join(dir, "hac-import-report.md"))
	if !strings.Contains(string(rep), "local.conf") || !strings.Contains(string(rep), "DOCS_TOKEN") {
		t.Errorf("report:\n%s", rep)
	}
}
