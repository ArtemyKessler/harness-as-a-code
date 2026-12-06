//go:build unix

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloneInitCommand(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	wc := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "c"}} {
		c := exec.Command("git", append([]string{"-C", wc, "-c", "user.name=D", "-c", "user.email=d@x"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	sha := strings.TrimSpace(gitOut(t, wc, "rev-parse", "HEAD"))
	seed, dir := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(seed, ".env.example"), []byte("A=1\n"), 0o644)
	code, out, e := run("clone-init", "--dir", dir, "--host-repo", filepath.Join(wc, ".git"), "--branch", "main",
		"--commit", sha, "--seed-dir", seed, "--seed-from", ".env.example", "--seed-to", ".env")
	if code != 0 || !strings.Contains(out, "created the agent clone on main") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".env")); string(b) != "A=1\n" {
		t.Fatalf(".env %q", b)
	}
	if code, _, _ := run("clone-init", "--dir", dir, "--commit", sha, "--seed-from", "x"); code == 0 {
		t.Fatal("unpaired --seed-from accepted")
	}
}
