package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
)

// ciRepo is a committed, locked repository with a CI-built base image.
func ciRepo(t *testing.T, extra map[string]string) string {
	t.Helper()
	t.Setenv("GITHUB_REPOSITORY", "") // the tests' own CI runner sets it
	fakeImages = true
	t.Cleanup(func() { fakeImages = false })
	files := map[string]string{
		"harness.yaml":               runtimeYAML,
		"harness/runtime/Dockerfile": "FROM debian\n",
		".claude/settings.json":      string(initGuardDoc()),
		".codex/hooks.json":          string(initGuardDoc()),
		"CODEOWNERS":                 "/harness.yaml @team\n",
	}
	for k, v := range extra {
		files[k] = v
	}
	dir := gitRepo(t, files)
	if code, out, e := run("-C", dir, "lock"); code != 0 {
		t.Fatalf("lock: %s %s", out, e)
	}
	gitCommitAll(t, dir)
	return dir
}

func gitCommitAll(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-q", "--no-verify", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func runD(d Deps, args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := RunWith(args, &o, &e, d)
	return code, o.String(), e.String()
}

func editLock(t *testing.T, dir string, f func(l *lock.Lock)) {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(dir, "harness.lock"))
	l, err := lock.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	f(l)
	os.WriteFile(filepath.Join(dir, "harness.lock"), l.Marshal(), 0o644)
}

func TestCICheckClean(t *testing.T) {
	dir := ciRepo(t, nil)
	if code, out, e := run("-C", dir, "ci", "check"); code != 0 || !strings.Contains(out, "ok") {
		t.Fatalf("%d %s %s", code, out, e)
	}
}

func TestCICheckLocalCommitted(t *testing.T) {
	dir := ciRepo(t, map[string]string{"harness.local.yaml": "version: 1\n"})
	if code, out, _ := run("-C", dir, "ci", "check"); code != 1 || !strings.Contains(out, "local.committed") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestCICheckGuardChanged(t *testing.T) {
	dir := ciRepo(t, map[string]string{".claude/settings.json": `{"hooks":{}}`})
	if code, out, _ := run("-C", dir, "ci", "check"); code != 1 || !strings.Contains(out, "guard.changed") || !strings.Contains(out, ".claude/settings.json") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestCICheckDigestMissing(t *testing.T) {
	dir := ciRepo(t, nil)
	editLock(t, dir, func(l *lock.Lock) { p := l.Images["runtime"]; p.Digest = ""; l.Images["runtime"] = p })
	if code, out, _ := run("-C", dir, "ci", "check"); code != 1 || !strings.Contains(out, "lock.digest-missing") || !strings.Contains(out, "wait for the CI job base-image") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestCICheckTagMismatch(t *testing.T) {
	dir := ciRepo(t, nil)
	editLock(t, dir, func(l *lock.Lock) {
		p := l.Images["runtime"]
		p.Digest = "sha256:" + strings.Repeat("c", 64)
		l.Images["runtime"] = p
	})
	code, out, _ := run("-C", dir, "ci", "check")
	if code != 1 || !strings.Contains(out, "image.tag") || !strings.Contains(out, "hac lock --only runtime --upgrade") {
		t.Fatalf("%d %s", code, out)
	}
	// the recovery the message names works
	if code, out, e := run("-C", dir, "lock", "--only", "runtime", "--upgrade"); code != 0 {
		t.Fatalf("lock %d %s %s", code, out, e)
	}
	if code, out, _ := run("-C", dir, "ci", "check"); code != 0 {
		t.Fatalf("after relock %d %s", code, out)
	}
}

func TestCICheckMissingArm64(t *testing.T) {
	dir := ciRepo(t, nil)
	d := fakeDeps()
	inner := d.Resolvers.Image
	d.Resolvers.Image = func(ref string) (lock.ImageInfo, error) {
		info, err := inner(ref)
		info.Platforms = []string{"linux/amd64"}
		return info, err
	}
	if code, out, _ := runD(d, "-C", dir, "ci", "check"); code != 1 || !strings.Contains(out, "image.platform") || !strings.Contains(out, "linux/arm64") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestCICheckRepoLabel(t *testing.T) {
	dir := ciRepo(t, nil)
	d := fakeDeps()
	inner := d.Resolvers.Image
	d.Resolvers.Image = func(ref string) (lock.ImageInfo, error) {
		info, err := inner(ref)
		info.Labels["dev.hac.repo"] = "acme/app"
		return info, err
	}
	env := map[string]string{"GITHUB_REPOSITORY": "acme/other"}
	d.Getenv = func(k string) string { return env[k] }
	if code, out, _ := runD(d, "-C", dir, "ci", "check"); code != 1 || !strings.Contains(out, "image.repo") {
		t.Fatalf("%d %s", code, out)
	}
	env["GITHUB_REPOSITORY"] = "acme/app"
	if code, out, _ := runD(d, "-C", dir, "ci", "check"); code != 0 {
		t.Fatalf("%d %s", code, out)
	}
	delete(env, "GITHUB_REPOSITORY")
	if code, out, _ := runD(d, "-C", dir, "ci", "check"); code != 0 {
		t.Fatalf("outside Actions: %d %s", code, out)
	}
}

func TestCICheckAttest(t *testing.T) {
	dir := ciRepo(t, map[string]string{"harness.yaml": strings.Replace(runtimeYAML, "hac-base }", "hac-base, attest: true }", 1)})
	gitIn(t, dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	d := fakeDeps()
	d.Attest = func(_ context.Context, _, repo string) error {
		if repo != "acme/app" {
			t.Errorf("repo %q", repo)
		}
		return os.ErrPermission
	}
	if code, out, _ := runD(d, "-C", dir, "ci", "check"); code != 1 || !strings.Contains(out, "image.attest") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestCICheckAttestNoRepo(t *testing.T) {
	dir := ciRepo(t, map[string]string{"harness.yaml": strings.Replace(runtimeYAML, "hac-base }", "hac-base, attest: true }", 1)})
	d := fakeDeps()
	d.Attest = func(context.Context, string, string) error { t.Error("called without a repo"); return nil }
	if code, out, _ := runD(d, "-C", dir, "ci", "check"); code != 1 || !strings.Contains(out, "GITHUB_REPOSITORY") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestCICheckCodeownersHint(t *testing.T) {
	dir := ciRepo(t, map[string]string{"CODEOWNERS": "* @all\n"})
	code, out, _ := run("-C", dir, "ci", "check")
	if code != 0 || !strings.Contains(out, "CODEOWNERS") {
		t.Fatalf("%d %s", code, out)
	}
}
