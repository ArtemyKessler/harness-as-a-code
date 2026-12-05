package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const okYAML = "version: 1\nagents: { claude-code: { version: \"2.x\" }, codex: { version: \"0.x\" } }\nmcp:\n  github: { image: \"ghcr.io/x@sha256:1\", network: [api.github.com] }\npermissions: { allow: [\"Bash(npm test)\"] }\nnetwork: { egress: [api.anthropic.com] }\n"

func repo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func run(args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := Run(args, &o, &e)
	return code, o.String(), e.String()
}

func TestValidateOK(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML})
	code, out, errOut := run("-C", dir, "validate")
	if code != 0 || out != "" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestValidateViolations(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML, "harness.local.yaml": "version: 1\nnetwork: { egress: [evil.com] }\n"})
	code, out, _ := run("-C", dir, "validate")
	if code != 1 || !strings.Contains(out, "local.egress") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestValidateParseError(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": "version: 1\nbogus: true\n"})
	if code, _, _ := run("-C", dir, "validate"); code != 2 {
		t.Fatalf("code=%d", code)
	}
}

func TestRenderWritesFiles(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML})
	out := filepath.Join(t.TempDir(), "r")
	if code, _, e := run("-C", dir, "render", "--out", out); code != 0 {
		t.Fatalf("code=%d err=%s", code, e)
	}
	for _, p := range []string{"claude-code/etc/claude-code/managed-settings.json", "codex/etc/codex/config.toml", "snapshot.json"} {
		if _, err := os.Stat(filepath.Join(out, p)); err != nil {
			t.Error(err)
		}
	}
}

func TestPlanAgainstSelf(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML})
	if code, _, e := run("-C", dir, "render"); code != 0 {
		t.Fatalf("render: %s", e)
	}
	code, out, e := run("-C", dir, "plan")
	if code != 0 || !strings.HasPrefix(out, "No changes.\n") {
		t.Fatalf("code=%d out=%q err=%q", code, out, e)
	}
	code, out, _ = run("-C", t.TempDir(), "plan")
	if code != 2 {
		t.Fatalf("plan without harness.yaml: code=%d out=%q", code, out)
	}
}

func TestPlanShowsChanges(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML})
	code, out, _ := run("-C", dir, "plan")
	if code != 0 || !strings.Contains(out, "+ allow:Bash(npm test)") || !strings.Contains(out, "+ egress:mcp:github:api.github.com") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	code, out, _ = run("-C", dir, "plan", "--json")
	if code != 0 || !strings.Contains(out, `"changes"`) {
		t.Fatalf("json: code=%d out=%s", code, out)
	}
}

func TestInitCreatesGuards(t *testing.T) {
	dir := t.TempDir()
	if code, _, e := run("-C", dir, "init"); code != 0 {
		t.Fatalf("init: %s", e)
	}
	for _, p := range []string{"harness.yaml", "harness/rules/.keep", ".claude/settings.json", ".codex/hooks.json"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Error(err)
		}
	}
	gi, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if !strings.Contains(string(gi), ".hac/") || !strings.Contains(string(gi), "harness.local.yaml") {
		t.Fatalf(".gitignore = %q", gi)
	}
	if code, _, _ := run("-C", dir, "validate"); code != 0 {
		t.Fatalf("validate after init: %d", code)
	}
	if code, _, _ := run("-C", dir, "init"); code != 2 {
		t.Fatalf("second init: %d", code)
	}
}

func TestRenderOutDoesNotWipeForeignDir(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML})
	out := t.TempDir()
	keep := filepath.Join(out, "important", "file")
	_ = os.MkdirAll(filepath.Dir(keep), 0o755)
	_ = os.WriteFile(keep, []byte("x"), 0o644)
	if code, _, _ := run("-C", dir, "render", "--out", out); code != 2 {
		t.Fatalf("render into foreign dir: code=%d", code)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("foreign file deleted")
	}
}

func TestSymlinkOutsideRepoRejected(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outside, []byte("host secret"), 0o644)
	dir := repo(t, map[string]string{"harness.yaml": okYAML + "instructions: [AGENTS.md]\n"})
	if err := os.Symlink(outside, filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	if code, _, _ := run("-C", dir, "validate"); code != 2 {
		t.Fatalf("code=%d", code)
	}
}
