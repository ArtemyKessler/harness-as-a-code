package resolve

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// skillRepo commits files (path → content; "->target" makes a symlink) and returns its file:// URL.
func skillRepo(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := filepath.Join(t.TempDir(), name)
	os.MkdirAll(repo, 0o755)
	gitRun(t, repo, "init", "-q")
	gitRun(t, repo, "config", "core.autocrlf", "false")
	for p, c := range files {
		dst := filepath.Join(repo, p)
		os.MkdirAll(filepath.Dir(dst), 0o755)
		if target, ok := strings.CutPrefix(c, "->"); ok {
			os.Symlink(target, dst)
			continue
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(p, ".sh") {
			mode = 0o755
		}
		os.WriteFile(dst, []byte(c), mode)
	}
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-qm", "init")
	return "file://" + repo
}

func lockIt(t *testing.T, url string) (string, string) {
	t.Helper()
	c, h, err := Git(t.TempDir())(url, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return c, h
}

func TestMaterializeSingleSkill(t *testing.T) {
	url := skillRepo(t, "review.git", map[string]string{"SKILL.md": "s", "ref/a.md": "a"})
	c, h := lockIt(t, url)
	dst := filepath.Join(t.TempDir(), "skills")
	names, err := Materialize(t.TempDir(), url, c, h, dst)
	if err != nil || !reflect.DeepEqual(names, []string{"review"}) {
		t.Fatal(names, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "review", "ref", "a.md")); string(b) != "a" {
		t.Fatalf("got %q", b)
	}
}

func TestMaterializeMultiSkill(t *testing.T) {
	url := skillRepo(t, "team-skills", map[string]string{"a/SKILL.md": "a", "b/SKILL.md": "b", "README.md": "r", "c/x.md": "not a skill"})
	c, h := lockIt(t, url)
	dst := filepath.Join(t.TempDir(), "skills")
	names, err := Materialize(t.TempDir(), url, c, h, dst)
	if err != nil || !reflect.DeepEqual(names, []string{"a", "b"}) {
		t.Fatal(names, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "c")); err == nil {
		t.Fatal("c is not a skill")
	}
	empty := skillRepo(t, "none", map[string]string{"README.md": "r"})
	c, h = lockIt(t, empty)
	if _, err := Materialize(t.TempDir(), empty, c, h, filepath.Join(t.TempDir(), "s")); err == nil || !strings.Contains(err.Error(), "SKILL.md") {
		t.Fatal(err)
	}
}

func TestMaterializeHashMismatch(t *testing.T) {
	url := skillRepo(t, "x", map[string]string{"SKILL.md": "s"})
	c, _ := lockIt(t, url)
	_, err := Materialize(t.TempDir(), url, c, "sha256:"+strings.Repeat("0", 64), filepath.Join(t.TempDir(), "s"))
	if err == nil || !strings.Contains(err.Error(), "content does not match harness.lock") {
		t.Fatal(err)
	}
}

func TestMaterializeRejectsSymlink(t *testing.T) {
	url := skillRepo(t, "x", map[string]string{"SKILL.md": "s", "passwd": "->/etc/passwd"})
	c, h := lockIt(t, url)
	_, err := Materialize(t.TempDir(), url, c, h, filepath.Join(t.TempDir(), "s"))
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatal(err)
	}
}

func TestMaterializeKeepsCRLF(t *testing.T) {
	url := skillRepo(t, "crlf", map[string]string{"SKILL.md": "a\r\nb\r\n"})
	c, h := lockIt(t, url)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "input")
	dst := filepath.Join(t.TempDir(), "s")
	if _, err := Materialize(t.TempDir(), url, c, h, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "crlf", "SKILL.md")); string(b) != "a\r\nb\r\n" {
		t.Fatalf("bytes changed: %q", b)
	}
}

func TestMaterializeExecBit(t *testing.T) {
	url := skillRepo(t, "x", map[string]string{"SKILL.md": "s", "run.sh": "#!/bin/sh\n"})
	c, h := lockIt(t, url)
	dst := filepath.Join(t.TempDir(), "s")
	if _, err := Materialize(t.TempDir(), url, c, h, dst); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(filepath.Join(dst, "x", "run.sh"))
	md, _ := os.Stat(filepath.Join(dst, "x", "SKILL.md"))
	if st.Mode().Perm() != 0o755 || md.Mode().Perm() != 0o644 {
		t.Fatal(st.Mode(), md.Mode())
	}
}
