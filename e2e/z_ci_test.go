//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
)

// ciEnv is a second repository whose base image goes through the CI flow against a local registry.
type ciEnv struct {
	dir, registry, image string
	environ              []string
}

var ci *ciEnv

func (c *ciEnv) hac(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	saved := e.environ
	e.environ = c.environ
	defer func() { e.environ = saved }()
	return e.cmd(e.bin, append([]string{"-C", c.dir}, args...)...)
}

func (c *ciEnv) git(t *testing.T, args ...string) {
	t.Helper()
	if code, out, errOut := e.cmd("git", append([]string{"-C", c.dir}, args...)...); code != 0 {
		t.Fatalf("git %v: %s %s", args, out, errOut)
	}
}

// localBase is a base image already on this daemon that the sandbox accepts (node, npm, sshd, git).
func localBase(t *testing.T) string {
	t.Helper()
	if !e.prepared {
		return sandbox.DefaultBase
	}
	code, out, _ := e.cmd("docker", "images", "--format", "{{.Repository}}:{{.Tag}}", "hac-base-"+e.project)
	ref := strings.TrimSpace(strings.Split(out, "\n")[0])
	if code != 0 || ref == "" {
		t.Fatal("prepared base of the main fixture not found (TestUp must run first)")
	}
	return ref
}

func ciSetup(t *testing.T) *ciEnv {
	t.Helper()
	if ci != nil {
		return ci
	}
	code, out, errOut := e.cmd("docker", "run", "-d", "--rm", "--label", "dev.hac.project=hac-e2e-ci", "-p", "127.0.0.1::5000", "mirror.gcr.io/library/registry:2")
	if code != 0 {
		t.Fatalf("registry: %s %s", out, errOut)
	}
	id := strings.TrimSpace(out)
	t.Cleanup(func() {
		if t.Failed() || ci == nil {
			e.cmd("docker", "rm", "-f", id)
		}
	})
	code, portOut, _ := e.cmd("docker", "port", id, "5000/tcp")
	hostPort := strings.TrimSpace(strings.Split(portOut, "\n")[0])
	if code != 0 || hostPort == "" {
		t.Fatalf("registry port: %q", portOut)
	}
	c := &ciEnv{dir: filepath.Join(e.work, "ci-repo"), registry: hostPort, image: hostPort + "/acme/app/hac-base"}
	files := map[string]string{
		"harness.yaml": "version: 1\nagents: { claude-code: { version: \"2.x\" } }\nnetwork: { egress: [allowed.test] }\n" +
			"runtime: { base: harness/runtime/Dockerfile, image: " + c.image + " }\n",
		"harness/runtime/Dockerfile":    "FROM " + localBase(t) + "\nCOPY a.sh /opt/hac-ci/a.sh\n",
		"harness/runtime/a.sh":          "echo one\n",
		"harness/runtime/.dockerignore": "notes/\n",
		"harness/runtime/notes/x.md":    "ignored\n",
		".gitignore":                    "harness.local.yaml\n.hac/\n.devcontainer/hac/\n",
	}
	for p, body := range files {
		full := filepath.Join(c.dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if e.cred != nil {
		if err := run(e.work, "chown", "-R", "1000:1000", c.dir); err != nil {
			t.Fatal(err)
		}
	}
	c.environ = append(append([]string{}, e.environ...), "HAC_TEST_PLATFORMS=linux/amd64")
	c.git(t, "init", "-q", "-b", "main")
	c.git(t, "-c", "user.name=E2E", "-c", "user.email=e2e@test", "add", "-A")
	c.git(t, "-c", "user.name=E2E", "-c", "user.email=e2e@test", "commit", "-q", "-m", "ci fixture")
	ci = c
	return c
}

func TestCIBuildLockUp(t *testing.T) {
	requireUp(t)
	c := ciSetup(t)
	code, out, errOut := c.hac(t, "ci", "build-base", "--push", "--platforms", "linux/amd64")
	if code != 0 || !strings.Contains(out, "pushed "+c.image+":ctx-") {
		t.Fatalf("build-base: %d\n%s\n%s", code, out, errOut)
	}
	if code, out, errOut := c.hac(t, "lock"); code != 0 || strings.Contains(errOut, "not built yet") {
		t.Fatalf("lock: %d\n%s\n%s", code, out, errOut)
	}
	b, _ := os.ReadFile(filepath.Join(c.dir, "harness.lock"))
	if !strings.Contains(string(b), `"digest": "sha256:`) {
		t.Fatalf("lock without digest:\n%s", b)
	}
	c.git(t, "add", "harness.lock")
	c.git(t, "-c", "user.name=E2E", "-c", "user.email=e2e@test", "commit", "-q", "-m", "lock")
	if code, out, errOut := c.hac(t, "ci", "check"); code != 0 {
		t.Fatalf("ci check: %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut = c.hac(t, "up")
	defer c.hac(t, "down", "--volumes", "--force")
	if code != 0 || strings.Contains(out, "local-build") {
		t.Fatalf("up: %d\n%s\n%s", code, out, errOut)
	}
	if code, out, _ := c.hac(t, "exec", "--", "cat", "/opt/hac-ci/a.sh"); code != 0 || !strings.Contains(out, "echo one") {
		t.Fatalf("base content in the sandbox: %d %q", code, out)
	}
}

func TestCIBuildIdempotent(t *testing.T) {
	requireUp(t)
	c := ciSetup(t)
	code, out, errOut := c.hac(t, "ci", "build-base", "--push", "--platforms", "linux/amd64")
	if code != 0 || !strings.Contains(out, "already built") {
		t.Fatalf("second build-base: %d\n%s\n%s", code, out, errOut)
	}
	// a file excluded by .dockerignore does not change the tag
	os.WriteFile(filepath.Join(c.dir, "harness/runtime/notes/x.md"), []byte("changed\n"), 0o644)
	c.git(t, "add", "-A")
	if code, out, _ := c.hac(t, "ci", "build-base", "--push", "--platforms", "linux/amd64"); code != 0 || !strings.Contains(out, "already built") {
		t.Fatalf("ignored change rebuilt: %s", out)
	}
	c.git(t, "-c", "user.name=E2E", "-c", "user.email=e2e@test", "commit", "-q", "-m", "notes")
}

func TestCIContextChange(t *testing.T) {
	requireUp(t)
	c := ciSetup(t)
	b, _ := os.ReadFile(filepath.Join(c.dir, "harness.lock"))
	old := between(string(b), `"context": "sha256:`, `"`)
	os.WriteFile(filepath.Join(c.dir, "harness/runtime/a.sh"), []byte("echo two\n"), 0o644)
	c.git(t, "add", "-A")
	if code, out, _ := c.hac(t, "validate"); code != 1 || !strings.Contains(out, "lock.hash-mismatch") {
		t.Fatalf("validate after change: %d %s", code, out)
	}
	code, out, errOut := c.hac(t, "ci", "build-base", "--push", "--platforms", "linux/amd64")
	if code != 0 || !strings.Contains(out, "pushed") || strings.Contains(out, old) {
		t.Fatalf("rebuild: %d\n%s\n%s", code, out, errOut)
	}
	if code, out, errOut := e.cmd("docker", "pull", "-q", c.image+":ctx-"+old); code != 0 {
		t.Fatalf("old tag gone: %s %s", out, errOut)
	}
	e.cmd("docker", "rm", "-f", registryID(t))
}

func between(s, a, b string) string {
	_, rest, ok := strings.Cut(s, a)
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(rest, b)
	return v
}

func registryID(t *testing.T) string {
	_, out, _ := e.cmd("docker", "ps", "-q", "--filter", "label=dev.hac.project=hac-e2e-ci")
	return strings.TrimSpace(out)
}
