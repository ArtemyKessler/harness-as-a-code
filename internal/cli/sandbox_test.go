package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/ArtemyKessler/harness-as-a-code/internal/attest"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	resolvers "github.com/ArtemyKessler/harness-as-a-code/internal/lock/resolve"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
)

// fakeDocker records docker invocations and answers the queries hac up makes.
type fakeDocker struct {
	calls  []string
	failOn string // Run fails when the joined args contain it
	ps     string // answer to compose ps
	code   int    // exit code of exec'd commands
	server string // docker server version ("" → 29.0.0)
	onRun  func(cmd string)
	// runIO answers a Run itself when it returns handled (fetch tests stream a real bundle)
	runIO func(cmd string, st docker.IO) (handled bool, err error)
	// out answers an Output itself when ok
	out  func(cmd string) (b []byte, ok bool, err error)
	envs map[string][]string // Run command → the IO.Env it got
}

func (f *fakeDocker) Run(_ context.Context, st docker.IO, args ...string) error {
	c := strings.Join(args, " ")
	f.calls = append(f.calls, c)
	if len(st.Env) > 0 {
		if f.envs == nil {
			f.envs = map[string][]string{}
		}
		f.envs[c] = st.Env
	}
	if f.onRun != nil {
		f.onRun(c)
	}
	if f.runIO != nil {
		if handled, err := f.runIO(c, st); handled {
			return err
		}
	}
	if f.failOn != "" && strings.Contains(c, f.failOn) {
		return fmt.Errorf("docker failed: %s", f.failOn)
	}
	if f.code != 0 && strings.Contains(c, " exec ") {
		return &ExitCodeError{Code: f.code}
	}
	return nil
}

func (f *fakeDocker) Output(_ context.Context, args ...string) ([]byte, error) {
	c := strings.Join(args, " ")
	f.calls = append(f.calls, c)
	if f.out != nil {
		if b, ok, err := f.out(c); ok {
			return b, err
		}
	}
	switch {
	case strings.HasPrefix(c, "version"):
		if f.server == "" {
			return []byte("29.0.0\n"), nil
		}
		return []byte(f.server + "\n"), nil
	case strings.HasPrefix(c, "image inspect"):
		return []byte(`{"Entrypoint":["/srv"],"Cmd":["stdio"]}`), nil
	case strings.Contains(c, " port ssh-relay 2222"):
		return []byte("127.0.0.1:49153\n"), nil
	case strings.Contains(c, "cat /var/lib/hac-ssh/ssh_host_ed25519_key.pub"):
		return []byte("ssh-ed25519 AAAAC3NzaHOST root@sandbox\n"), nil
	case strings.Contains(c, " ps "):
		return []byte(f.ps), nil
	}
	return nil, nil
}

func (f *fakeDocker) called(sub string) bool {
	for _, c := range f.calls {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

const sandboxYAML = `version: 1
agents: { claude-code: { version: "2.x" }, codex: { version: "0.x" } }
network: { egress: [api.anthropic.com, "git.internal:2222"], registries: [registry.npmjs.org] }
volumes: [node_modules]
mcp:
  github: { image: "ghcr.io/github/mcp:1", secrets: [GITHUB_TOKEN], network: [api.github.com] }
  tool: { command: ./harness/tools/t.sh, network: [], mounts: ["workspace:ro"] }
`

const sandboxLocal = `version: 1
secrets:
  GITHUB_TOKEN: { env: HAC_TEST_GH }
`

type sbx struct {
	dir   string
	deps  Deps
	dock  *fakeDocker
	env   map[string]string
	state string
}

func newSbx(t *testing.T, files map[string]string) *sbx {
	t.Helper()
	all := map[string]string{
		"harness.yaml": sandboxYAML, "harness.local.yaml": sandboxLocal, "harness/tools/t.sh": "#!/bin/sh\n",
		".git/HEAD": "ref: refs/heads/main\n", ".git/config": "[core]\n", ".git/hooks/pre-commit.sample": "#",
	}
	for k, v := range files {
		if v == "" {
			delete(all, k)
		} else {
			all[k] = v
		}
	}
	dir := repo(t, all)
	for _, d := range []string{".git/objects", ".git/refs/heads"} { // a repository git itself accepts
		os.MkdirAll(filepath.Join(dir, d), 0o755)
	}
	// stage first: hac lock hashes the base-image context from the git index
	if out, err := exec.Command("git", "-C", dir, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v %s", err, out)
	}
	if code, out, e := run("-C", dir, "lock"); code != 0 {
		t.Fatalf("lock: code=%d out=%s err=%s", code, out, e)
	}
	// one commit: hac up clones HEAD for the agent
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-q", "--no-verify", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	s := &sbx{dir: dir, dock: &fakeDocker{}, env: map[string]string{"HAC_TEST_GH": "tok-123"}}
	s.deps = fakeDeps()
	s.deps.Docker = s.dock
	s.deps.Home, s.deps.CacheHome = t.TempDir(), t.TempDir()
	s.deps.UID, s.deps.GID = 1000, 1000
	s.deps.Rand = rand.Reader
	s.deps.Now = func() time.Time { return time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC) }
	s.deps.Getenv = func(k string) string { return s.env[k] }
	s.deps.GitIdentity = func(string) (string, string) { return "Dev", "dev@example.com" }
	abs, _ := filepath.Abs(dir)
	s.state = sandbox.StateDir(s.deps.CacheHome, sandbox.ProjectName(abs))
	return s
}

func (s *sbx) run(args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := RunWith(append([]string{"-C", s.dir}, args...), &o, &e, s.deps)
	return code, o.String(), e.String()
}

func TestUpHappyPath(t *testing.T) {
	s := newSbx(t, nil)
	code, out, errOut := s.run("up")
	if code != 0 {
		t.Fatalf("up: %d\n%s\n%s", code, out, errOut)
	}
	abs, _ := filepath.Abs(s.dir)
	project := sandbox.ProjectName(abs)
	cf := filepath.Join(abs, ".hac", "compose.yaml")
	order := []string{
		"pull ghcr.io/github/mcp:1@sha256:" + strings.Repeat("a", 64),
		"pull " + sandbox.EnvoyImage,
		strings.Join(docker.Compose(project, cf, "build"), " "),
		strings.Join(docker.Compose(project, cf, "up", "-d", "--wait", "--remove-orphans", "--force-recreate"), " "),
	}
	i := 0
	for _, c := range s.dock.calls {
		if i < len(order) && c == order[i] {
			i++
		}
	}
	if i != len(order) {
		t.Fatalf("docker calls out of order (matched %d):\n%s", i, strings.Join(s.dock.calls, "\n"))
	}
	for _, p := range []string{".hac/compose.yaml", ".hac/build/agent.Dockerfile", ".hac/build/mcp-github.Dockerfile",
		".hac/build/mcp-tool.Dockerfile", ".hac/envoy/agent.yaml", ".hac/envoy/tcp-agent.yaml", ".hac/envoy/mcp-github.yaml",
		".hac/envoy/mcp-tool.yaml", ".hac/envoy/ssh-relay.yaml", ".devcontainer/hac/devcontainer.json",
		".hac/render/claude-code/etc/claude-code/managed-settings.json", ".hac/render/claude-code/home/agent/.claude/skills"} {
		if _, err := os.Stat(filepath.Join(abs, p)); err != nil {
			t.Errorf("missing %s", p)
		}
	}
	mcp, _ := os.ReadFile(filepath.Join(abs, ".hac/build/mcp-github.Dockerfile"))
	if !strings.Contains(string(mcp), `CMD ["/srv","stdio"]`) {
		t.Errorf("image command not wrapped:\n%s", mcp)
	}
	sec := filepath.Join(s.state, "secrets", "github", "GITHUB_TOKEN")
	if st, err := os.Stat(sec); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("secret file: %v %v", st, err)
	}
	if st, _ := os.Stat(filepath.Dir(sec)); st.Mode().Perm() != 0o700 {
		t.Fatal("secrets dir must be 0700")
	}
	if b, _ := os.ReadFile(sec); string(b) != "tok-123" {
		t.Fatalf("secret %q", b)
	}
	if st, _ := os.Stat(filepath.Join(s.state, "pki", "ca.key")); st.Mode().Perm() != 0o600 {
		t.Fatal("CA key must be 0600")
	}
	if st, _ := os.Stat(filepath.Join(s.state, "pki", "leaves", "registry.npmjs.org.key")); st.Mode().Perm() != 0o600 {
		t.Fatal("leaf key must be 0600: the envoy runs as the host user")
	}
	if _, err := os.Stat(filepath.Join(s.deps.Home, ".ssh", "config")); err == nil {
		t.Fatal("hac up without a terminal must not touch ~/.ssh/config")
	}
	if !strings.Contains(out, "ssh -F ") {
		t.Fatalf("no ssh hint: %s", out)
	}
	entry, _ := os.ReadFile(filepath.Join(s.deps.Home, ".config", "hac", "ssh", "config.d", project))
	if !strings.Contains(string(entry), "Host "+project+"\n") || !strings.Contains(string(entry), "Port 49153") {
		t.Fatalf("ssh entry: %s", entry)
	}
	kh, _ := os.ReadFile(filepath.Join(s.state, "ssh", "known_hosts"))
	if !strings.HasPrefix(string(kh), "[127.0.0.1]:49153 ssh-ed25519 AAAAC3NzaHOST") {
		t.Fatalf("known_hosts: %q", kh)
	}
	var st State
	b, err := os.ReadFile(filepath.Join(s.state, "state.json"))
	if err != nil || json.Unmarshal(b, &st) != nil || st.Project != project || st.SSHPort != 49153 || st.Baseline["harness.yaml"] == "" || st.Baseline[".git/config"] != "" {
		t.Fatalf("state: %s %v", b, err)
	}
	if !strings.Contains(out, project) {
		t.Fatalf("summary: %s", out)
	}
}

func TestUpRefusesStaleLock(t *testing.T) {
	s := newSbx(t, nil)
	os.WriteFile(filepath.Join(s.dir, "harness/tools/t.sh"), []byte("#!/bin/sh\necho changed\n"), 0o644)
	if code, out, _ := s.run("up"); code != 1 || !strings.Contains(out, "lock.hash-mismatch") {
		t.Fatalf("code %d: %s", code, out)
	}
	if len(s.dock.calls) != 0 {
		t.Fatalf("docker called: %v", s.dock.calls)
	}
}

const runtimeLine = "runtime: { base: ./harness/runtime/Dockerfile, image: ghcr.io/acme/app/hac-base }\n"

func newRuntimeSbx(t *testing.T, built bool, extra string) *sbx {
	t.Helper()
	t.Setenv("GITHUB_REPOSITORY", "") // the tests' own CI runner sets it
	fakeImages = built
	t.Cleanup(func() { fakeImages = false })
	return newSbx(t, map[string]string{
		"harness.yaml":               sandboxYAML + strings.Replace(runtimeLine, " }", extra+" }", 1),
		"harness/runtime/Dockerfile": "FROM debian\nCOPY a.sh /opt/\n",
		"harness/runtime/a.sh":       "echo a\n",
	})
}

func TestUpPullsBaseByDigest(t *testing.T) {
	s := newRuntimeSbx(t, true, "")
	if code, out, e := s.run("up"); code != 0 {
		t.Fatalf("up: %s %s", out, e)
	}
	ref := "ghcr.io/acme/app/hac-base@sha256:" + strings.Repeat("b", 64)
	if !s.dock.called("pull "+ref) || s.dock.called("build -f") {
		t.Fatalf("calls %v", s.dock.calls)
	}
	df, _ := os.ReadFile(filepath.Join(s.dir, ".hac", "build", "agent.Dockerfile"))
	if !strings.Contains(string(df), "FROM "+ref) {
		t.Fatalf("agent Dockerfile:\n%s", df)
	}
}

func TestUpNoDigestRefuses(t *testing.T) {
	s := newRuntimeSbx(t, false, "")
	code, out, _ := s.run("up")
	if code != 1 || !strings.Contains(out, "not in harness.lock yet") || !strings.Contains(out, "hac up --build") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestUpBuildUsesTar(t *testing.T) {
	s := newRuntimeSbx(t, false, "")
	var stdin []byte
	s.dock.runIO = func(cmd string, st docker.IO) (bool, error) {
		if strings.HasPrefix(cmd, "build ") && st.Stdin != nil {
			stdin, _ = io.ReadAll(st.Stdin)
		}
		return false, nil
	}
	os.WriteFile(filepath.Join(s.dir, "harness/runtime/b.sh"), []byte("new"), 0o644) // uncommitted experiment
	if code, out, e := s.run("up", "--build"); code != 0 {
		t.Fatalf("up --build: %s %s", out, e)
	}
	var build string
	for _, c := range s.dock.calls {
		if strings.HasPrefix(c, "build ") {
			build = c
		}
	}
	if !strings.HasPrefix(build, "build -f Dockerfile -t hac-base-") || !strings.HasSuffix(build, " -") {
		t.Fatalf("build call %q", build)
	}
	names := map[string]bool{}
	tr := tar.NewReader(bytes.NewReader(stdin))
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names[h.Name] = true
	}
	if !names["Dockerfile"] || !names["a.sh"] || !names["b.sh"] {
		t.Fatalf("tar entries %v", names)
	}
}

func TestUpAttestFailure(t *testing.T) {
	s := newRuntimeSbx(t, true, ", attest: true")
	gitIn(t, s.dir, "remote", "add", "origin", "git@github.com:acme/app.git")
	s.deps.Attest = func(_ context.Context, ref, repo string) error {
		if repo != "acme/app" || !strings.HasPrefix(ref, "ghcr.io/acme/app/hac-base@sha256:") {
			t.Errorf("attest %s %s", ref, repo)
		}
		return fmt.Errorf("no attestation")
	}
	if code, out, e := s.run("up"); code == 0 || !strings.Contains(out+e, "no attestation") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
}

func TestUpAttestNoGHWarns(t *testing.T) {
	s := newRuntimeSbx(t, true, ", attest: true")
	gitIn(t, s.dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	s.deps.Attest = func(context.Context, string, string) error { return attest.ErrNoGH }
	code, out, e := s.run("up")
	if code != 0 || !strings.Contains(e, "gh not found, attestation not checked") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
}

func TestUpAttestUnavailableWarns(t *testing.T) {
	s := newRuntimeSbx(t, true, ", attest: true")
	gitIn(t, s.dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	s.deps.Attest = func(context.Context, string, string) error {
		return fmt.Errorf("x: %w: run gh auth login", attest.ErrUnavailable)
	}
	if code, out, e := s.run("up"); code != 0 || !strings.Contains(e, "attestation not checked") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
}

func TestUpAttestNoRepoWarns(t *testing.T) {
	s := newRuntimeSbx(t, true, ", attest: true")
	s.deps.Attest = func(context.Context, string, string) error { t.Error("called without a repo"); return nil }
	if code, out, e := s.run("up"); code != 0 || !strings.Contains(e, "attestation not checked") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func (s *sbx) absDir() string { a, _ := filepath.Abs(s.dir); return a }

func TestUpProtectedChangesNeedAccept(t *testing.T) {
	s := newSbx(t, nil)
	if code, _, e := s.run("up"); code != 0 {
		t.Fatal(e)
	}
	os.MkdirAll(filepath.Join(s.dir, "sub", ".codex"), 0o755)
	os.WriteFile(filepath.Join(s.dir, "sub", ".codex", "config.toml"), []byte("x"), 0o644)
	code, out, _ := s.run("up")
	if code != 1 || !strings.Contains(out, "added sub/.codex/config.toml") || !strings.Contains(out, "--accept-changes") {
		t.Fatalf("code %d: %s", code, out)
	}
	if code, _, e := s.run("up", "--accept-changes"); code != 0 {
		t.Fatal(e)
	}
	if code, _, e := s.run("up"); code != 0 {
		t.Fatalf("accepted changes must become the new baseline: %s", e)
	}
}

func TestUpMissingSecret(t *testing.T) {
	s := newSbx(t, nil)
	s.env = map[string]string{}
	if code, out, _ := s.run("up"); code != 1 || !strings.Contains(out, "mcp github: secret GITHUB_TOKEN is empty") {
		t.Fatalf("code %d: %s", code, out)
	}
	s2 := newSbx(t, map[string]string{"harness.local.yaml": ""})
	if code, out, _ := s2.run("up"); code != 1 || !strings.Contains(out, "mcp github: secret GITHUB_TOKEN has no source in harness.local.yaml") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestUpSecretNeverInOutput(t *testing.T) {
	s := newSbx(t, nil)
	code, out, errOut := s.run("up")
	if code != 0 {
		t.Fatal(errOut)
	}
	if strings.Contains(out+errOut+strings.Join(s.dock.calls, "\n"), "tok-123") {
		t.Fatal("secret leaked to output or docker args")
	}
	filepath.Walk(filepath.Join(s.dir, ".hac"), func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("tok-123")) {
				t.Errorf("secret in %s", p)
			}
		}
		return nil
	})
}

func TestUpDockerFailureNoState(t *testing.T) {
	s := newSbx(t, nil)
	s.dock.failOn = "up -d"
	code, _, errOut := s.run("up")
	if code != 2 || !strings.Contains(errOut, "up: start:") {
		t.Fatalf("code %d: %s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(s.state, "state.json")); err == nil {
		t.Fatal("state.json written after a failed up")
	}
}

func TestUpSkillNameCollision(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	skills := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"}} {
		exec.Command("git", append([]string{"-C", skills}, args...)...).Run()
	}
	os.MkdirAll(filepath.Join(skills, "a"), 0o755)
	os.WriteFile(filepath.Join(skills, "a", "SKILL.md"), []byte("git a"), 0o644)
	exec.Command("git", "-C", skills, "add", ".").Run()
	if out, err := exec.Command("git", "-C", skills, "commit", "-qm", "x").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	const url = "https://example.com/skills"
	yaml := strings.Replace(sandboxYAML, "volumes:", "skills: [./harness/skills/*, \"git+"+url+"@v1\"]\nvolumes:", 1)
	dir := repo(t, map[string]string{"harness.yaml": yaml, "harness.local.yaml": sandboxLocal, "harness/tools/t.sh": "#!/bin/sh\n",
		"harness/skills/a/SKILL.md": "local a", ".git/HEAD": "ref: refs/heads/main\n", ".git/config": "[core]\n"})
	s := &sbx{dir: dir, dock: &fakeDocker{}, env: map[string]string{"HAC_TEST_GH": "tok"}}
	s.deps = fakeDeps()
	commit, hash, err := resolvers.Git(t.TempDir())("file://"+skills, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	s.deps.Resolvers.Git = func(string, string) (string, string, error) { return commit, hash, nil }
	// pre-seed hac's git cache for the https URL so up materializes offline
	s.deps.GitCache = t.TempDir()
	sum := sha256.Sum256([]byte(url))
	cache := filepath.Join(s.deps.GitCache, "repos", hex.EncodeToString(sum[:8]))
	for _, args := range [][]string{{"init", "-q", "--bare", cache}, {"--git-dir", cache, "fetch", "-q", "file://" + skills, "HEAD"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	if code, out, e := s.run("lock"); code != 0 {
		t.Fatalf("lock: %s %s", out, e)
	}
	s.deps.Docker = s.dock
	s.deps.Home, s.deps.CacheHome = t.TempDir(), t.TempDir()
	s.deps.Rand, s.deps.Now = rand.Reader, time.Now
	s.deps.UID, s.deps.GID = 1000, 1000
	s.deps.Getenv = func(k string) string { return s.env[k] }
	s.deps.GitIdentity = func(string) (string, string) { return "", "" }
	code, out, _ := s.run("up")
	if code != 1 || !strings.Contains(out, "a already exists") {
		t.Fatalf("code %d: %s", code, out)
	}
}

const psHealthy = `{"Service":"agent","State":"running","Health":"healthy"}
{"Service":"egress-agent","State":"running","Health":""}
{"Service":"tcp-agent","State":"running","Health":""}
{"Service":"mcp-github","State":"running","Health":"healthy"}
{"Service":"egress-mcp-github","State":"running","Health":""}
{"Service":"mcp-tool","State":"running","Health":"healthy"}
{"Service":"egress-mcp-tool","State":"running","Health":""}
{"Service":"ssh-relay","State":"running","Health":""}
{"Service":"mcp-harness","State":"running","Health":"healthy"}
`

func upped(t *testing.T) *sbx {
	t.Helper()
	s := newSbx(t, nil)
	if code, out, e := s.run("up"); code != 0 {
		t.Fatalf("up: %s %s", out, e)
	}
	s.dock.ps = psHealthy
	s.dock.calls = nil
	return s
}

func TestDriftClean(t *testing.T) {
	s := upped(t)
	if code, out, e := s.run("drift"); code != 0 {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	for _, c := range s.dock.calls {
		if strings.HasPrefix(c, "pull") || strings.Contains(c, "image inspect") {
			t.Fatalf("drift must not pull or inspect: %s", c)
		}
	}
}

func TestDriftGeneratedEdited(t *testing.T) {
	s := upped(t)
	f := filepath.Join(s.dir, ".hac", "render", "claude-code", "etc", "claude-code", "managed-settings.json")
	os.WriteFile(f, []byte("{}"), 0o644)
	os.WriteFile(filepath.Join(s.dir, ".hac", "compose.yaml"), []byte("x"), 0o644)
	code, out, _ := s.run("drift")
	if code != 1 || !strings.Contains(out, "generated .hac/render/claude-code/etc/claude-code/managed-settings.json") || !strings.Contains(out, "generated .hac/compose.yaml") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestDriftNewProtectedFile(t *testing.T) {
	s := upped(t)
	os.MkdirAll(filepath.Join(s.dir, "sub", ".claude"), 0o755)
	os.WriteFile(filepath.Join(s.dir, "sub", ".claude", "settings.json"), []byte("{}"), 0o644)
	if code, out, _ := s.run("drift"); code != 1 || !strings.Contains(out, "protected sub/.claude/settings.json: added") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestDriftSandboxDown(t *testing.T) {
	s := upped(t)
	s.dock.ps = strings.Replace(psHealthy, `"Service":"mcp-tool","State":"running"`, `"Service":"mcp-tool","State":"exited"`, 1)
	if code, out, _ := s.run("drift"); code != 1 || !strings.Contains(out, "sandbox mcp-tool: exited") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestDriftNotUp(t *testing.T) {
	s := newSbx(t, nil)
	if code, _, e := s.run("drift"); code != 2 || !strings.Contains(e, "sandbox is not up: run hac up") {
		t.Fatalf("code %d: %s", code, e)
	}
}

func TestRunRefusesOnDrift(t *testing.T) {
	s := upped(t)
	os.MkdirAll(filepath.Join(s.dir, "sub", ".claude"), 0o755)
	os.WriteFile(filepath.Join(s.dir, "sub", ".claude", "settings.json"), []byte("{}"), 0o644)
	code, out, _ := s.run("run", "claude-code")
	if code != 1 || !strings.Contains(out, "hac up --accept-changes") {
		t.Fatalf("code %d: %s", code, out)
	}
	if s.dock.called(" agent claude") {
		t.Fatal("agent started despite drift")
	}
}

func TestRunUnknownAgent(t *testing.T) {
	s := upped(t)
	if code, _, _ := s.run("run", "cursor"); code != 2 {
		t.Fatal(code)
	}
}

func TestRunExecArgs(t *testing.T) {
	s := upped(t)
	if code, out, e := s.run("run", "codex", "--", "--version"); code != 0 {
		t.Fatalf("%s %s", out, e)
	}
	want := "exec -T --user agent agent codex --version"
	if !s.dock.called(want) {
		t.Fatalf("want %q in %v", want, s.dock.calls)
	}
	s.deps.TTY = true
	s.run("run", "claude-code")
	if !s.dock.called("exec -it --user agent agent claude") {
		t.Fatalf("tty: %v", s.dock.calls)
	}
}

func TestExecPropagatesExitCode(t *testing.T) {
	s := upped(t)
	s.dock.code = 3
	code, _, _ := s.run("exec", "--", "npm", "test")
	if code != 3 || !s.dock.called("exec -T --user agent -w /workspace agent npm test") {
		t.Fatalf("code %d %v", code, s.dock.calls)
	}
}

func TestShellWarnsOnDrift(t *testing.T) {
	s := upped(t)
	os.MkdirAll(filepath.Join(s.dir, "sub", ".claude"), 0o755)
	os.WriteFile(filepath.Join(s.dir, "sub", ".claude", "settings.json"), []byte("{}"), 0o644)
	code, _, e := s.run("shell")
	if code != 0 || !strings.Contains(e, "warning: drift") || !s.dock.called("exec -T --user agent agent bash -l") {
		t.Fatalf("code %d %s %v", code, e, s.dock.calls)
	}
}

func TestDownRemovesSSHEntry(t *testing.T) {
	s := upped(t)
	abs, _ := filepath.Abs(s.dir)
	entry := sshEntryPath(s.deps, sandbox.ProjectName(abs))
	if code, _, e := s.run("down", "--volumes", "--force"); code != 0 {
		t.Fatal(e)
	}
	if !s.dock.called("down --volumes") {
		t.Fatal(s.dock.calls)
	}
	for _, p := range []string{entry, filepath.Join(s.state, "state.json")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s still exists", p)
		}
	}
}

// The agent user takes the host UID; a root host would make the agent root in its container.
func TestUpRefusesRootHost(t *testing.T) {
	s := newSbx(t, nil)
	s.deps.UID = 0
	code, _, e := s.run("up")
	if code != 2 || !strings.Contains(e, "as root") || len(s.dock.calls) != 0 {
		t.Fatalf("code %d: %s\n%v", code, e, s.dock.calls)
	}
}

// The SSH relay is part of the sandbox: drift reports it when it is down.
func TestDriftSSHRelayDown(t *testing.T) {
	s := upped(t)
	s.dock.ps = strings.Replace(psHealthy, `"Service":"ssh-relay","State":"running"`, `"Service":"ssh-relay","State":"exited"`, 1)
	if code, out, _ := s.run("drift"); code != 1 || !strings.Contains(out, "ssh-relay") {
		t.Fatalf("code %d: %s", code, out)
	}
}

// Review C3: down must not turn agent-made harness changes into the next baseline.
func TestDownUpStillNeedsAccept(t *testing.T) {
	s := upped(t)
	os.MkdirAll(filepath.Join(s.dir, ".vscode"), 0o755)
	os.WriteFile(filepath.Join(s.dir, ".vscode", "tasks.json"), []byte("{}"), 0o644)
	if code, _, e := s.run("down"); code != 0 {
		t.Fatal(e)
	}
	if code, out, _ := s.run("up"); code != 1 || !strings.Contains(out, "added .vscode/tasks.json") {
		t.Fatalf("up after down: %d %s", code, out)
	}
	if code, _, _ := s.run("drift"); code != 2 {
		t.Fatalf("a refused up must leave the sandbox not up, drift %d", code)
	}
}

// Review C2: bind-mounted inputs change on every up without changing service definitions,
// so compose must recreate the containers.
func TestUpForceRecreates(t *testing.T) {
	s := upped(t)
	if code, _, e := s.run("up"); code != 0 {
		t.Fatal(e)
	}
	if !s.dock.called("up -d --wait --remove-orphans --force-recreate") {
		t.Fatal(s.dock.calls)
	}
}

// Review C2: a failed re-up has already rewritten the mounted render/secrets/PKI, so the
// running sandbox would keep going with half-replaced inputs; it is stopped instead (fail closed).
func TestUpFailureStopsRunningSandbox(t *testing.T) {
	s := upped(t)
	s.dock.failOn = "compose.yaml build"
	code, _, errOut := s.run("up")
	if code != 2 || !strings.Contains(errOut, "stopped") {
		t.Fatalf("code %d: %s", code, errOut)
	}
	if !s.dock.called(" down") {
		t.Fatalf("sandbox not stopped: %v", s.dock.calls)
	}
	if code, _, _ := s.run("drift"); code != 2 {
		t.Fatalf("drift %d, want 2 (not up)", code)
	}
}

// Review I2: before Docker 26 the embedded DNS forwards lookups from internal networks to the
// host resolvers, a DNS exfiltration path out of the sandbox.
func TestUpRefusesOldDocker(t *testing.T) {
	s := newSbx(t, nil)
	s.dock.server = "25.0.5"
	code, _, e := s.run("up")
	if code != 2 || !strings.Contains(e, "Docker 26") || s.dock.called("compose") {
		t.Fatalf("code %d: %s\n%v", code, e, s.dock.calls)
	}
}

func (s *sbx) git(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", s.dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func (s *sbx) write(t *testing.T, rel, content string) {
	t.Helper()
	p := filepath.Join(s.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// The accepted baseline is written before the containers start, so a failed start keeps it.
func TestUpWritesBaselineBeforeStart(t *testing.T) {
	s := newSbx(t, nil)
	seen := false
	s.dock.onRun = func(c string) {
		if strings.Contains(c, "up -d") {
			_, err := os.Stat(filepath.Join(s.state, "baseline.json"))
			seen = err == nil
		}
	}
	if code, _, e := s.run("up"); code != 0 || !seen {
		t.Fatalf("code %d, baseline present at start: %v %s", code, seen, e)
	}
}

func TestUpCreatesRequestsAndLogsDirs(t *testing.T) {
	s := newSbx(t, nil)
	var seen bool
	s.dock.onRun = func(c string) {
		if strings.Contains(c, " up ") {
			_, e1 := os.Stat(filepath.Join(s.dir, ".hac", "requests"))
			_, e2 := os.Stat(filepath.Join(s.dir, ".hac", "logs", "proxy"))
			seen = e1 == nil && e2 == nil
		}
	}
	if code, out, e := s.run("up"); code != 0 {
		t.Fatalf("up: %s %s", out, e)
	}
	if !seen {
		t.Fatal(".hac/requests and .hac/logs/proxy must exist before compose up")
	}
	b, _ := os.ReadFile(filepath.Join(s.dir, ".hac", "compose.yaml"))
	if !strings.Contains(string(b), "mcp-harness:") || !strings.Contains(string(b), "HAC_LOCK_HASH: sha256:") ||
		!strings.Contains(string(b), "HAC_AGENTS: claude-code@") {
		t.Fatalf("compose:\n%s", b)
	}
}

func TestDriftHarnessServiceDown(t *testing.T) {
	s := upped(t)
	s.dock.ps = strings.Replace(psHealthy, `{"Service":"mcp-harness","State":"running","Health":"healthy"}`+"\n", "", 1)
	if code, out, _ := s.run("drift"); code != 1 || !strings.Contains(out, "sandbox mcp-harness: not running") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestPKILeafKeys0600(t *testing.T) {
	s := upped(t)
	keys, _ := filepath.Glob(filepath.Join(s.state, "pki", "leaves", "*.key"))
	if len(keys) == 0 {
		t.Fatal("no leaf keys")
	}
	for _, k := range keys {
		if fi, _ := os.Stat(k); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", k, fi.Mode().Perm())
		}
	}
}

func TestUpPrintsPendingRequests(t *testing.T) {
	s := newSbx(t, nil)
	q := &requests.Request{ID: "20261206-aaaa0000", Title: "t", Layer: requests.Team, FiledAt: time.Now()}
	os.MkdirAll(filepath.Join(s.dir, ".hac", "requests"), 0o755)
	if err := (requests.Store{Dir: filepath.Join(s.dir, ".hac", "requests")}).Create(q); err != nil {
		t.Fatal(err)
	}
	code, out, e := s.run("up")
	if code != 0 || !strings.Contains(out+e, "1 pending harness change requests: hac requests") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	s.dock.ps = psHealthy
	if _, out, e := s.run("run", "claude-code"); !strings.Contains(out+e, "1 pending harness change requests") {
		t.Fatalf("run: %s %s", out, e)
	}
}

// Agent clone: a command MCP and the pre_tool hooks run from the read-only host copy.
func TestUpRunsHostFilesFromHostRepo(t *testing.T) {
	s := newSbx(t, map[string]string{
		"harness.yaml":           sandboxYAML + "hooks:\n  pre_tool:\n    - { match: Bash, run: ./harness/hooks/check.sh }\n",
		"harness/hooks/check.sh": "#!/bin/sh\n",
	})
	if code, out, e := s.run("up"); code != 0 {
		t.Fatalf("up: %s %s", out, e)
	}
	cf, _ := os.ReadFile(filepath.Join(s.dir, ".hac", "compose.yaml"))
	for _, want := range []string{"target: /etc/hac/repo/harness/tools\n", "target: /etc/hac/repo/harness/hooks/check.sh\n"} {
		if !strings.Contains(string(cf), want) {
			t.Errorf("compose lacks %q", want)
		}
	}
	df, _ := os.ReadFile(filepath.Join(s.dir, ".hac", "build", "mcp-tool.Dockerfile"))
	if !strings.Contains(string(df), "/etc/hac/repo/harness/tools/t.sh") {
		t.Errorf("mcp command not from host repo:\n%s", df)
	}
}

func TestUpRunsCloneInit(t *testing.T) {
	s := newSbx(t, map[string]string{
		"harness.yaml": sandboxYAML + "workspace:\n  seed:\n    - .env.example: .env\n    - missing.conf\n",
		".env.example": "A=1\n",
	})
	sha := strings.TrimSpace(gitOut(t, s.dir, "rev-parse", "HEAD"))
	if code, out, e := s.run("up"); code != 0 {
		t.Fatalf("up: %s %s", out, e)
	}
	ci, upAt := -1, -1
	for i, c := range s.dock.calls {
		if strings.Contains(c, " run --rm --no-deps -T --user 1000:1000 ") && strings.Contains(c, " agent clone-init ") {
			ci = i
			for _, want := range []string{"--entrypoint /usr/local/lib/hac/hac", "--branch main", "--commit " + sha,
				"--seed-from .env.example --seed-to .env", "--seed-from missing.conf --seed-to missing.conf",
				filepath.Join(s.state, "seed") + ":/run/hac/seed:ro"} {
				if !strings.Contains(c, want) {
					t.Errorf("clone-init lacks %q: %s", want, c)
				}
			}
		}
		if strings.Contains(c, " up -d ") {
			upAt = i
		}
	}
	if ci < 0 || upAt < 0 || ci > upAt {
		t.Fatalf("clone-init must run before compose up: %d %d\n%v", ci, upAt, s.dock.calls)
	}
	if b, _ := os.ReadFile(filepath.Join(s.state, "seed", ".env.example")); string(b) != "A=1\n" {
		t.Fatalf("seed not staged: %q", b)
	}
	if _, err := os.Stat(filepath.Join(s.state, "seed", "missing.conf")); err == nil {
		t.Fatal("missing seed staged")
	}
	logb, _ := os.ReadFile(filepath.Join(s.dir, ".hac", "logs", "host.jsonl"))
	if !strings.Contains(string(logb), `"clone.init"`) || !strings.Contains(string(logb), sha) {
		t.Fatalf("no clone.init event: %s", logb)
	}
}

func TestUpSeedRefusesSymlink(t *testing.T) {
	s := newSbx(t, map[string]string{"harness.yaml": sandboxYAML + "workspace:\n  seed: [config.local]\n"})
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("s3cret"), 0o600)
	os.Symlink(secret, filepath.Join(s.dir, "config.local"))
	if code, out, e := s.run("up"); code != 0 {
		t.Fatalf("up: %s %s", out, e)
	}
	if _, err := os.Lstat(filepath.Join(s.state, "seed", "config.local")); err == nil {
		t.Fatal("a symlinked seed source was staged")
	}
}

func TestUpRefusesUnbornHead(t *testing.T) {
	s := newSbx(t, nil)
	os.RemoveAll(filepath.Join(s.dir, ".git"))
	exec.Command("git", "-C", s.dir, "init", "-q", "-b", "main").Run()
	if code, out, e := s.run("up"); code == 0 || !strings.Contains(out+e, "no commits yet") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
}

func TestCheckHostRepoRefuses(t *testing.T) {
	cases := map[string]func(gd string){
		"shallow": func(gd string) { os.WriteFile(filepath.Join(gd, "shallow"), []byte("x\n"), 0o644) },
		"partial": func(gd string) {
			exec.Command("git", "--git-dir="+gd, "config", "extensions.partialclone", "origin").Run()
		},
		"alternates": func(gd string) {
			os.WriteFile(filepath.Join(gd, "objects", "info", "alternates"), []byte("/x\n"), 0o644)
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			s := newSbx(t, nil)
			gd := filepath.Join(s.dir, ".git")
			os.MkdirAll(filepath.Join(gd, "objects", "info"), 0o755)
			if err := checkHostRepo(sandbox.GitLayout{GitDir: gd, CommonDir: gd}); err != nil {
				t.Fatalf("clean repo refused: %v", err)
			}
			setup(gd)
			err := checkHostRepo(sandbox.GitLayout{GitDir: gd, CommonDir: gd})
			if err == nil || !strings.Contains(err.Error(), "hac needs a complete local repository to clone for the agent") {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestUpIgnoresOldGitBaselineKeys(t *testing.T) {
	s := upped(t)
	b, _ := os.ReadFile(filepath.Join(s.state, baselineFile))
	var bl map[string]string
	json.Unmarshal(b, &bl)
	bl[".git/config"], bl[".git/hooks/x"] = "sha256:00", "sha256:11"
	os.WriteFile(filepath.Join(s.state, baselineFile), mustJSON(t, bl), 0o644)
	if code, out, e := s.run("up"); code != 0 {
		t.Fatalf("old .git keys need --accept-changes: %d %s %s", code, out, e)
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func cloneHarnessDrift(s *sbx) {
	s.dock.runIO = func(cmd string, st docker.IO) (bool, error) {
		if !strings.Contains(cmd, " agent /usr/local/lib/hac/hac harness-check") {
			return false, nil
		}
		st.Stdout.Write([]byte("CLAUDE.md\nsub/\x1b[31mAGENTS.md\n"))
		return true, &ExitCodeError{Code: 1}
	}
}

func TestDriftReportsCloneHarness(t *testing.T) {
	s := upped(t)
	cloneHarnessDrift(s)
	code, out, _ := s.run("drift")
	if code != 1 || !strings.Contains(out, "clone CLAUDE.md: harness file not made by the human") ||
		!strings.Contains(out, `sub/\u001b[31mAGENTS.md`) || strings.Contains(out, "\x1b") {
		t.Fatalf("code %d: %q", code, out)
	}
	if !s.dock.called("exec -T --user 1000:1000 agent /usr/local/lib/hac/hac harness-check") {
		t.Fatal(s.dock.calls)
	}
}

func TestDriftCloneCheckFailureIsDrift(t *testing.T) {
	s := upped(t)
	s.dock.runIO = func(cmd string, st docker.IO) (bool, error) {
		if strings.Contains(cmd, "harness-check") {
			return true, &ExitCodeError{Code: 2}
		}
		return false, nil
	}
	if code, out, _ := s.run("drift"); code != 1 || !strings.Contains(out, "clone harness-check") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestRunRefusesCloneHarnessDrift(t *testing.T) {
	s := upped(t)
	cloneHarnessDrift(s)
	code, out, _ := s.run("run", "codex")
	if code != 1 || !strings.Contains(out, "hac up --accept-changes does not accept them") {
		t.Fatalf("code %d: %s", code, out)
	}
	if s.dock.called(" agent codex") {
		t.Fatal("agent started despite clone drift")
	}
}

func TestSSHInclusionConsent(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".config", "hac", "ssh", "config.d"), 0o755)
	cfg := filepath.Join(home, ".ssh", "config")
	entry := filepath.Join(home, ".config", "hac", "ssh", "config.d", "p")
	read := func() string { b, _ := os.ReadFile(cfg); return string(b) }
	var out strings.Builder

	// a "no" in a terminal leaves the file alone and is remembered
	d := Deps{Home: home, TTY: true, Stdin: strings.NewReader("n\n")}
	if err := sshInclusion(d, entry, "p", false, &out); err != nil || read() != "" {
		t.Fatalf("declined: %v %q", err, read())
	}
	d.Stdin = strings.NewReader("y\n")
	out.Reset()
	if err := sshInclusion(d, entry, "p", false, &out); err != nil || read() != "" || strings.Contains(out.String(), "[y/N]") {
		t.Fatalf("asked again after no: %v %q %s", err, read(), out.String())
	}
	// --ssh-config adds the line and keeps a backup
	os.MkdirAll(filepath.Dir(cfg), 0o700)
	os.WriteFile(cfg, []byte("Host x\n"), 0o600)
	if err := sshInclusion(d, entry, "p", true, &out); err != nil || read() != "Include ~/.config/hac/ssh/config.d/*\nHost x\n" {
		t.Fatalf("--ssh-config: %v %q", err, read())
	}
	if b, _ := os.ReadFile(cfg + ".hac-bak"); string(b) != "Host x\n" {
		t.Fatalf("backup %q", b)
	}

	// a "yes" in a terminal adds it
	home2 := t.TempDir()
	os.MkdirAll(filepath.Join(home2, ".config", "hac", "ssh"), 0o755)
	d2 := Deps{Home: home2, TTY: true, Stdin: strings.NewReader("yes\n")}
	if err := sshInclusion(d2, entry, "p", false, &out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home2, ".ssh", "config")); !strings.HasPrefix(string(b), "Include ") {
		t.Fatalf("yes: %q", b)
	}
}
