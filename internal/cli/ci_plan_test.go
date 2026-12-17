package cli

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const planYAML = "version: 1\nagents:\n  claude-code: { version: \"2.x\" }\nnetwork:\n  egress: [api.anthropic.com]\n"

// planRepo commits base files on main, then the head change on branch pr.
func planRepo(t *testing.T, base map[string]string, head map[string]string) string {
	t.Helper()
	dir := gitRepo(t, base)
	exec.Command("git", "-C", dir, "branch", "-M", "main").Run()
	if _, err := os.Stat(filepath.Join(dir, "harness.yaml")); err == nil {
		if code, out, e := run("-C", dir, "lock"); code != 0 {
			t.Fatalf("lock: %s %s", out, e)
		}
		gitCommitAll(t, dir)
	}
	exec.Command("git", "-C", dir, "checkout", "-q", "-b", "pr").Run()
	for p, c := range head {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755)
		os.WriteFile(filepath.Join(dir, p), []byte(c), 0o644)
	}
	if code, out, e := run("-C", dir, "lock"); code != 0 {
		t.Fatalf("lock head: %s %s", out, e)
	}
	gitCommitAll(t, dir)
	return dir
}

func TestCIPlanAgainstMergeBase(t *testing.T) {
	dir := planRepo(t, map[string]string{"harness.yaml": planYAML},
		map[string]string{"harness.yaml": strings.Replace(planYAML, "[api.anthropic.com]", "[api.anthropic.com, evil.example.com]", 1)})
	code, out, e := run("-C", dir, "ci", "plan", "--base", "main")
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, e)
	}
	att := strings.Index(out, "Needs attention")
	if att < 0 || !strings.Contains(out[att:], "evil.example.com") || strings.Contains(out, "agent:claude-code") {
		t.Fatalf("report:\n%s", out)
	}
	// --full-out writes the untruncated report next to --out
	short, full := filepath.Join(t.TempDir(), "s.md"), filepath.Join(t.TempDir(), "f.md")
	if code, _, e := run("-C", dir, "ci", "plan", "--base", "main", "--out", short, "--full-out", full); code != 0 {
		t.Fatal(e)
	}
	if a, b := readFile(t, short), readFile(t, full); a == "" || a != b {
		t.Fatalf("short %q full %q", a, b)
	}
	// json
	code, out, _ = run("-C", dir, "ci", "plan", "--base", "main", "--format", "json")
	var v struct {
		Base    string `json:"base"`
		Changes []struct{ Key string }
	}
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v.Base != "main" || len(v.Changes) == 0 {
		t.Fatalf("json %d %s", code, out)
	}
}

func TestCIPlanBaseWithoutHarness(t *testing.T) {
	dir := planRepo(t, map[string]string{"README.md": "x"}, map[string]string{"harness.yaml": planYAML})
	out := filepath.Join(t.TempDir(), "plan.md")
	if code, o, e := run("-C", dir, "ci", "plan", "--base", "main", "--out", out); code != 0 {
		t.Fatalf("%d %s %s", code, o, e)
	}
	b, _ := os.ReadFile(out)
	if !strings.Contains(string(b), "main has no harness.yaml") || !strings.Contains(string(b), "agent:claude-code") {
		t.Fatalf("report:\n%s", b)
	}
}

func TestCIPlanBaseOldLock(t *testing.T) {
	dir := planRepo(t, map[string]string{"harness.yaml": planYAML}, map[string]string{"harness/rules/a.md": "rule"})
	// rewrite the base lock into something this hac cannot read, on a new base commit
	exec.Command("git", "-C", dir, "checkout", "-q", "main").Run()
	os.WriteFile(filepath.Join(dir, "harness.lock"), []byte(`{"lockVersion":9}`), 0o644)
	gitCommitAll(t, dir)
	exec.Command("git", "-C", dir, "checkout", "-q", "pr").Run()
	exec.Command("git", "-C", dir, "-c", "user.name=D", "-c", "user.email=d@d", "merge", "-q", "-s", "ours", "main", "-m", "m").Run()
	code, out, e := run("-C", dir, "ci", "plan", "--base", "main")
	if code != 0 || !strings.Contains(out, "could not be read") {
		t.Fatalf("%d %s %s", code, out, e)
	}
}

func TestCIPlanIgnoresLocalLayer(t *testing.T) {
	dir := planRepo(t, map[string]string{"harness.yaml": planYAML}, nil)
	os.WriteFile(filepath.Join(dir, "harness.local.yaml"), []byte("version: 1\nmodel: { claude-code: opus }\n"), 0o644)
	code, out, _ := run("-C", dir, "ci", "plan", "--base", "main")
	if code != 0 || strings.Contains(out, "opus") || !strings.Contains(out, "does not change") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestCIPlanArchivePathTraversal(t *testing.T) {
	for _, h := range []tar.Header{
		{Name: "../evil", Typeflag: tar.TypeReg},
		{Name: "/abs", Typeflag: tar.TypeReg},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../../etc"},
	} {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		tw.WriteHeader(&h)
		tw.Close()
		if err := extractTar(&buf, t.TempDir()); err == nil {
			t.Errorf("%s accepted", h.Name)
		}
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
