package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
)

type importRegistry struct {
	t      *testing.T
	forbid bool
}

func (r importRegistry) Latest(eco, name string) (string, error) {
	if r.forbid {
		r.t.Errorf("registry called for %s:%s with --offline", eco, name)
	}
	return "2.4.1", nil
}

// importRepo copies testdata/import into a temp git repo and home; local.conf stays untracked.
func importRepo(t *testing.T) (dir, home string) {
	t.Helper()
	root := t.TempDir()
	dir, home = filepath.Join(root, "repo"), filepath.Join(root, "home")
	if err := os.CopyFS(dir, os.DirFS("testdata/import/repo")); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(home, os.DirFS("testdata/import/home")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", ".mcp.json", ".claude", "harness"}} {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir, home
}

func importDeps(t *testing.T, forbid bool) Deps {
	d := fakeDeps()
	d.ImportRegistry = importRegistry{t: t, forbid: forbid}
	d.HostCmd = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		switch name {
		case "claude":
			return []byte("2.1.337 (Claude Code)"), nil
		case "codex":
			return []byte("codex-cli 0.174.0"), nil
		}
		return nil, errors.New("not found")
	}
	return d
}

func runImport(t *testing.T, d Deps, dir string, args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := RunWith(append([]string{"-C", dir, "import"}, args...), &o, &e, d)
	return code, o.String(), e.String()
}

func hashes(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	m := map[string][32]byte{}
	_ = filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() && !strings.Contains(p, "/.git/") {
			b, _ := os.ReadFile(p)
			m[p] = sha256.Sum256(b)
		}
		return nil
	})
	return m
}

func TestImportWritesDrafts(t *testing.T) {
	dir, home := importRepo(t)
	code, out, errOut := runImport(t, importDeps(t, false), dir, "--home", home, "--non-interactive")
	if code != 0 {
		t.Fatalf("import: %d %s %s", code, out, errOut)
	}
	for _, f := range []string{"harness.yaml", "harness.local.yaml", "harness/hooks/pre_tool-1.sh", "hac-import-report.md"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	if st, _ := os.Stat(filepath.Join(dir, "harness/hooks/pre_tool-1.sh")); st == nil || st.Mode()&0o111 == 0 {
		t.Error("hook script is not executable")
	}
	_, vs, err := policy.Resolve(os.DirFS(dir))
	if err != nil || len(vs) != 0 {
		t.Fatalf("drafts: %v %+v", err, vs)
	}
	if code, out, errOut := runImport(t, importDeps(t, false), dir, "--home", home, "--non-interactive", "--force"); code != 0 {
		t.Fatalf("import --force: %d %s %s", code, out, errOut)
	}
	gi, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	for _, l := range []string{"harness.local.yaml", "harness/local/", "hac-import-report.md", "harness.local.import.yaml"} {
		if n := strings.Count("\n"+string(gi), "\n"+l+"\n"); n != 1 {
			t.Errorf(".gitignore has %q %d times:\n%s", l, n, gi)
		}
	}
}

func TestImportSourcesUntouched(t *testing.T) {
	dir, home := importRepo(t)
	before := hashes(t, dir)
	beforeHome := hashes(t, home)
	if code, out, errOut := runImport(t, importDeps(t, false), dir, "--home", home, "--non-interactive"); code != 0 {
		t.Fatalf("import: %d %s %s", code, out, errOut)
	}
	after := hashes(t, dir)
	for p, h := range before {
		if after[p] != h {
			t.Errorf("%s changed", p)
		}
	}
	for p, h := range hashes(t, home) {
		if beforeHome[p] != h {
			t.Errorf("%s changed", p)
		}
	}
}

func TestImportRefusesExisting(t *testing.T) {
	dir, home := importRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "harness.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runImport(t, importDeps(t, false), dir, "--home", home, "--non-interactive")
	if code == 0 || !strings.Contains(errOut, "--force") {
		t.Fatalf("want refusal naming --force: %d %s", code, errOut)
	}
	if code, out, errOut := runImport(t, importDeps(t, false), dir, "--home", home, "--non-interactive", "--force"); code != 0 {
		t.Fatalf("--force: %d %s %s", code, out, errOut)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "harness.yaml")); string(b) != "version: 1\n" {
		t.Fatal("harness.yaml was changed")
	}
	for _, f := range []string{"harness.import.yaml", "harness.local.import.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Error(err)
		}
	}
}

func TestImportNonInteractive(t *testing.T) {
	dir, home := importRepo(t)
	d := importDeps(t, false)
	d.TTY, d.Stdin = false, strings.NewReader("1\n1\n1\n1\n")
	if code, out, errOut := runImport(t, d, dir, "--home", home); code != 0 {
		t.Fatalf("import: %d %s %s", code, out, errOut)
	}
	team, _ := os.ReadFile(filepath.Join(dir, "harness.yaml"))
	if !strings.Contains(string(team), "# from ~/.claude.json (personal): notes") || strings.Contains(string(team), "seed") {
		t.Fatalf("team:\n%s", team)
	}
	rep, _ := os.ReadFile(filepath.Join(dir, "hac-import-report.md"))
	if !strings.Contains(string(rep), "local.conf") {
		t.Fatalf("report misses local.conf:\n%s", rep)
	}
}

func TestImportInteractiveSeed(t *testing.T) {
	dir, home := importRepo(t)
	d := importDeps(t, false)
	d.TTY, d.Stdin = true, strings.NewReader("\n1\n") // notes → team (default), local.conf → seed
	if code, out, errOut := runImport(t, d, dir, "--home", home); code != 0 {
		t.Fatalf("import: %d %s %s", code, out, errOut)
	}
	team, _ := os.ReadFile(filepath.Join(dir, "harness.yaml"))
	if !strings.Contains(string(team), "seed: [local.conf]") {
		t.Fatalf("team:\n%s", team)
	}
}

func TestImportOffline(t *testing.T) {
	dir, home := importRepo(t)
	if code, out, errOut := runImport(t, importDeps(t, true), dir, "--home", home, "--non-interactive", "--offline"); code != 0 {
		t.Fatalf("import: %d %s %s", code, out, errOut)
	}
}

// Review Focus 1, end to end.
func TestImportNoSecretValues(t *testing.T) {
	dir, home := importRepo(t)
	code, out, errOut := runImport(t, importDeps(t, false), dir, "--home", home, "--non-interactive")
	if code != 0 {
		t.Fatalf("import: %d %s %s", code, out, errOut)
	}
	lits := []string{"ghp_abcdefghijklmnopqrstuvwxyz0123456789", "sk-ant-api03-abcdefghijklmnopqrstuvwxyz"}
	_ = filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() || strings.Contains(p, "/.git/") {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, l := range lits {
			if bytes.Contains(b, []byte(l)) {
				t.Errorf("%s contains a secret literal", p)
			}
		}
		return nil
	})
	for _, l := range lits {
		if strings.Contains(out+errOut, l) {
			t.Errorf("output contains a secret literal")
		}
	}
}

func TestImportSummary(t *testing.T) {
	dir, home := importRepo(t)
	_, out, _ := runImport(t, importDeps(t, false), dir, "--home", home, "--non-interactive")
	if !strings.Contains(out, "hac-import-report.md") || !strings.Contains(out, "hac lock") {
		t.Fatalf("summary:\n%s", out)
	}
}

// Final review 2: an existing personal layer is never overwritten.
func TestImportKeepsExistingLocal(t *testing.T) {
	dir, home := importRepo(t)
	mine := "version: 1\nsecrets:\n  MINE: { env: MINE }\n"
	if err := os.WriteFile(filepath.Join(dir, "harness.local.yaml"), []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runImport(t, importDeps(t, false), dir, "--home", home, "--non-interactive")
	if code == 0 || !strings.Contains(errOut, "--force") {
		t.Fatalf("want refusal: %d %s", code, errOut)
	}
	if code, out, errOut := runImport(t, importDeps(t, false), dir, "--home", home, "--non-interactive", "--force"); code != 0 {
		t.Fatalf("--force: %d %s %s", code, out, errOut)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "harness.local.yaml")); string(b) != mine {
		t.Fatalf("harness.local.yaml changed:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "harness.local.import.yaml")); err != nil {
		t.Fatal(err)
	}
}
