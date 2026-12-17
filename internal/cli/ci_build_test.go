package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
)

func buildDeps(t *testing.T, built bool) (Deps, *fakeDocker, map[string]string) {
	t.Helper()
	fd := &fakeDocker{}
	d := fakeDeps()
	d.Docker = fd
	env := map[string]string{"GITHUB_REPOSITORY": "acme/app", "GITHUB_SHA": "abc123", "GITHUB_SERVER_URL": "https://github.com",
		"GITHUB_RUN_ID": "42", "GITHUB_OUTPUT": filepath.Join(t.TempDir(), "out")}
	d.Getenv = func(k string) string { return env[k] }
	pushed := false
	fd.runIO = func(cmd string, st docker.IO) (bool, error) {
		if strings.HasPrefix(cmd, "buildx build") && strings.Contains(cmd, "--push") {
			pushed = true
		}
		return false, nil
	}
	inner := d.Resolvers.Image
	d.Resolvers.Image = func(ref string) (lock.ImageInfo, error) {
		if !built && !pushed {
			return lock.ImageInfo{}, lock.ErrImageNotFound
		}
		fakeImages = true
		defer func() { fakeImages = false }()
		return inner(ref)
	}
	return d, fd, env
}

func TestBuildBaseNoRuntime(t *testing.T) {
	dir := gitRepo(t, map[string]string{"harness.yaml": planYAML})
	d, fd, _ := buildDeps(t, false)
	if code, out, _ := runD(d, "-C", dir, "ci", "build-base"); code != 0 || !strings.Contains(out, "no runtime.base declared") || len(fd.calls) != 0 {
		t.Fatalf("%d %s %v", code, out, fd.calls)
	}
}

func TestBuildBaseSkipsExisting(t *testing.T) {
	dir := gitRepo(t, map[string]string{"harness.yaml": runtimeYAML, "harness/runtime/Dockerfile": "FROM debian\n"})
	d, fd, env := buildDeps(t, true)
	code, out, e := runD(d, "-C", dir, "ci", "build-base", "--push")
	if code != 0 || !strings.Contains(out, "already built") || len(fd.calls) != 0 {
		t.Fatalf("%d %s %s %v", code, out, e, fd.calls)
	}
	if b, _ := os.ReadFile(env["GITHUB_OUTPUT"]); !strings.Contains(string(b), "digest=sha256:") {
		t.Fatalf("outputs %q", b)
	}
}

func TestBuildBaseArgs(t *testing.T) {
	dir := gitRepo(t, map[string]string{"harness.yaml": runtimeYAML, "harness/runtime/Dockerfile": "FROM debian\n"})
	d, fd, _ := buildDeps(t, false)
	var stdin bool
	inner := fd.runIO
	fd.runIO = func(cmd string, st docker.IO) (bool, error) {
		stdin = stdin || st.Stdin != nil
		return inner(cmd, st)
	}
	if code, out, e := runD(d, "-C", dir, "ci", "build-base", "--push"); code != 0 {
		t.Fatalf("%d %s %s", code, out, e)
	}
	if len(fd.calls) != 1 {
		t.Fatalf("calls %v", fd.calls)
	}
	c := fd.calls[0]
	for _, want := range []string{"buildx build --platform linux/amd64,linux/arm64 -f Dockerfile -t ghcr.io/acme/app/hac-base:ctx-",
		"--label dev.hac.context=sha256:", "--label dev.hac.repo=acme/app", "--label dev.hac.commit=abc123",
		"--label dev.hac.run=https://github.com/acme/app/actions/runs/42", "--label org.opencontainers.image.source=https://github.com/acme/app", "--push -"} {
		if !strings.Contains(c, want) {
			t.Errorf("missing %q in %s", want, c)
		}
	}
	if !strings.HasSuffix(c, " -") || !stdin {
		t.Fatalf("context not on stdin: %s", c)
	}
}

func TestBuildBaseOutputs(t *testing.T) {
	dir := gitRepo(t, map[string]string{"harness.yaml": runtimeYAML, "harness/runtime/Dockerfile": "FROM debian\n"})
	d, _, env := buildDeps(t, false)
	code, out, e := runD(d, "-C", dir, "ci", "build-base", "--push", "--platforms", "linux/amd64")
	if code != 0 || !strings.Contains(e, "warning: building only linux/amd64") {
		t.Fatalf("%d %s %s", code, out, e)
	}
	b, _ := os.ReadFile(env["GITHUB_OUTPUT"])
	if !strings.Contains(string(b), "digest=sha256:"+strings.Repeat("b", 64)) || !strings.Contains(string(b), "image=ghcr.io/acme/app/hac-base:ctx-") || !strings.Contains(string(b), "name=ghcr.io/acme/app/hac-base\n") {
		t.Fatalf("outputs %q", b)
	}
}
