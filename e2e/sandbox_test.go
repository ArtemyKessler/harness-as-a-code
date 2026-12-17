//go:build e2e

// Live tests of hac up on a real Docker daemon. Run with `make e2e`.
//
// Environment:
//   - HAC_E2E_INTERNET=1: also test registry access through the TLS-intercepting proxy (needs direct internet
//     from containers).
//   - HAC_E2E_PROXY_CA=<file>: the host reaches the internet only through HTTPS_PROXY on loopback, with a
//     TLS-intercepting proxy whose CA is <file> and with Debian mirrors unreachable. The fixture then uses a
//     prepared base (testdata/prepared-base.Dockerfile, no apt) and builds reach the proxy through a forwarder
//     on the Docker bridge.
//
// When run as root, hac runs as UID/GID 1000 (with the docker socket's group): hac refuses a root host.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
)

const (
	echoToken = "e2e-secret-4f1c9a"
	claudeKey = "sk-ant-e2e-7d2b11"
	// codex signs in by subscription into its own e2e profile, never a developer's real login volume
	codexAuthVolume = "hac-auth-codex-e2e-test"
	hookScript      = "#!/bin/sh\nexit 0\n"
	localConf       = "mode=dev\n"
)

type env struct {
	root, work, home, repo, bin, project string
	environ                              []string
	cred                                 *syscall.Credential
	uid                                  int
	prepared                             bool
	fakenet                              string
	up                                   bool
}

var e *env

func TestMain(m *testing.M) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		fmt.Println("e2e: docker is not available, skipping")
		os.Exit(0)
	}
	s, err := setup()
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e setup:", err)
		if s != nil {
			s.teardown()
		}
		os.Exit(1)
	}
	e = s
	code := m.Run()
	if os.Getenv("HAC_E2E_KEEP") == "" {
		s.teardown()
	}
	os.Exit(code)
}

func run(dir string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return nil
}

func setup() (*env, error) {
	root, err := filepath.Abs("..")
	if err != nil {
		return nil, err
	}
	if err := run(root, "make", "runtime-image"); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp("", "hac-e2e-")
	if err != nil {
		return nil, err
	}
	s := &env{root: root, work: work, home: filepath.Join(work, "home"), repo: filepath.Join(work, "repo"),
		bin: filepath.Join(work, "hac"), uid: os.Getuid()}
	if err := os.Chmod(work, 0o755); err != nil {
		return s, err
	}
	// -tags e2e: HAC_TEST_PLATFORMS may narrow the base-image platforms (no QEMU here)
	if err := run(root, "go", "build", "-tags", "e2e", "-o", s.bin, "./cmd/hac"); err != nil {
		return s, err
	}
	if err := os.CopyFS(s.repo, os.DirFS(filepath.Join(root, "e2e", "testdata", "repo"))); err != nil {
		return s, err
	}
	if err := os.Rename(filepath.Join(s.repo, "gitignore"), filepath.Join(s.repo, ".gitignore")); err != nil {
		return s, err
	}
	if err := os.MkdirAll(filepath.Join(s.home, ".cache"), 0o755); err != nil {
		return s, err
	}
	if err := os.WriteFile(filepath.Join(s.home, "claude-key"), []byte(claudeKey+"\n"), 0o600); err != nil {
		return s, err
	}

	egress := []string{"allowed.test"}
	if os.Getenv("HAC_E2E_INTERNET") == "1" {
		egress = append(egress, "api.anthropic.com", "api.openai.com")
	}
	harness := fmt.Sprintf(`version: 1
agents: { claude-code: { version: "2.x" }, codex: { version: "0.x" } }
network: { egress: [%s], registries: [registry.npmjs.org] }
volumes: [node_modules]
mcp:
  echo: { command: ./harness/tools/echo-mcp, secrets: [ECHO_TOKEN], network: ["db.test:5432"], mounts: ["workspace:ro"] }
  pkg: { package: "npm:@modelcontextprotocol/server-everything@2", network: [] }
  relay: { url: "https://mcp.test/mcp", auth: header, headers: { X-Token: "${ECHO_TOKEN}" }, secrets: [ECHO_TOKEN], network: [] }
hooks: { pre_tool: [{ match: Bash, run: ./harness/hooks/check.sh }] }
workspace: { seed: [local.conf] }
services:
  db:
    image: mirror.gcr.io/library/postgres:16-alpine
    env: { POSTGRES_PASSWORD: "${gen.pg_admin}", POSTGRES_DB: app }
    ready: [pg_isready, -U, postgres]
    data: /var/lib/postgresql/data
    forward: ["5434:5432"]
generated: [pg_admin]
app_env:
  DATABASE_URL: postgresql://postgres:${gen.pg_admin}@db:5432/app
agent_env: [DEV_KEY]
exec:
  secrets: [REAL_KEY]
  network: ["host.docker.internal:%d"]
`, strings.Join(egress, ", "), hostPort)

	var dockerConfig string
	if ca := os.Getenv("HAC_E2E_PROXY_CA"); ca != "" {
		s.prepared = true
		harness += "runtime: { base: ./harness/e2e/base.Dockerfile, image: ghcr.io/acme/e2e/hac-base }\n"
		if err := os.MkdirAll(filepath.Join(s.repo, "harness", "e2e"), 0o755); err != nil {
			return s, err
		}
		for src, dst := range map[string]string{
			ca: "proxy-ca.crt", filepath.Join(root, "e2e", "testdata", "prepared-base.Dockerfile"): "base.Dockerfile"} {
			b, err := os.ReadFile(src)
			if err != nil {
				return s, err
			}
			if err := os.WriteFile(filepath.Join(s.repo, "harness", "e2e", dst), b, 0o644); err != nil {
				return s, err
			}
		}
		proxy, err := bridgeProxy()
		if err != nil {
			return s, err
		}
		dockerConfig = filepath.Join(work, "docker")
		if err := os.MkdirAll(dockerConfig, 0o755); err != nil {
			return s, err
		}
		cfg := fmt.Sprintf(`{"proxies":{"default":{"httpsProxy":%q,"noProxy":"localhost,127.0.0.1"}}}`, proxy)
		if err := os.WriteFile(filepath.Join(dockerConfig, "config.json"), []byte(cfg), 0o644); err != nil {
			return s, err
		}
	}
	if err := os.WriteFile(filepath.Join(s.repo, "harness.yaml"), []byte(harness), 0o644); err != nil {
		return s, err
	}
	if err := os.MkdirAll(filepath.Join(s.repo, "harness", "hooks"), 0o755); err != nil {
		return s, err
	}
	if err := os.WriteFile(filepath.Join(s.repo, "harness", "hooks", "check.sh"), []byte(hookScript), 0o755); err != nil {
		return s, err
	}
	// host-only, ignored files: .env must never reach the agent, local.conf is seeded once
	for name, content := range map[string]string{".env": "SECRET=" + echoToken + "\n", "local.conf": localConf} {
		if err := os.WriteFile(filepath.Join(s.repo, name), []byte(content), 0o644); err != nil {
			return s, err
		}
	}
	gi, err := os.OpenFile(filepath.Join(s.repo, ".gitignore"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return s, err
	}
	_, err = gi.WriteString(".env\nlocal.conf\n")
	gi.Close()
	if err != nil {
		return s, err
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"}, {"config", "user.name", "E2E Dev"}, {"config", "user.email", "dev@e2e.test"},
		{"add", "-A"}, {"commit", "-q", "-m", "fixture"},
	} {
		if err := run(s.repo, "git", args...); err != nil {
			return s, err
		}
	}

	if s.uid == 0 {
		gid, err := socketGID()
		if err != nil {
			return s, err
		}
		s.uid = 1000
		s.cred = &syscall.Credential{Uid: 1000, Gid: 1000, Groups: []uint32{gid}}
		if err := run(work, "chown", "-R", "1000:1000", work); err != nil {
			return s, err
		}
	}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k != "HOME" && !strings.HasPrefix(k, "XDG_") && k != "DOCKER_CONFIG" {
			s.environ = append(s.environ, kv)
		}
	}
	s.environ = append(s.environ, "HOME="+s.home, "XDG_CACHE_HOME="+filepath.Join(s.home, ".cache"), "ECHO_TOKEN="+echoToken,
		"HAC_E2E_DEV_KEY="+devKey, "HAC_E2E_REAL_KEY="+realKey)
	if dockerConfig != "" {
		s.environ = append(s.environ, "DOCKER_CONFIG="+dockerConfig)
	}
	s.project = sandbox.ProjectName(s.repo)
	if code, out, errOut := s.hac("lock"); code != 0 {
		return s, fmt.Errorf("hac lock: %d\n%s%s", code, out, errOut)
	}
	return s, nil
}

// bridgeProxy forwards the Docker bridge gateway to the loopback HTTPS_PROXY so build containers reach it.
func bridgeProxy() (string, error) {
	p := os.Getenv("HTTPS_PROXY")
	if p == "" {
		p = os.Getenv("https_proxy")
	}
	u, err := url.Parse(p)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("HAC_E2E_PROXY_CA needs HTTPS_PROXY (got %q)", p)
	}
	out, err := exec.Command("docker", "network", "inspect", "bridge", "-f", "{{(index .IPAM.Config 0).Gateway}}").Output()
	if err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp", strings.TrimSpace(string(out))+":0")
	if err != nil {
		return "", err
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				up, err := net.Dial("tcp", u.Host)
				if err != nil {
					return
				}
				defer up.Close()
				go func() { _, _ = io.Copy(up, c); _ = up.(*net.TCPConn).CloseWrite() }()
				_, _ = io.Copy(c, up)
			}()
		}
	}()
	return "http://" + ln.Addr().String(), nil
}

func socketGID() (uint32, error) {
	var st syscall.Stat_t
	if err := syscall.Stat("/var/run/docker.sock", &st); err != nil {
		return 0, err
	}
	return st.Gid, nil
}

func (s *env) teardown() {
	if s.fakenet != "" {
		_ = exec.Command("docker", "rm", "-f", s.fakenet).Run()
	}
	if s.project != "" {
		s.hac("down", "--volumes", "--force")
		_ = exec.Command("docker", "volume", "rm", codexAuthVolume).Run()
	}
	_ = os.RemoveAll(s.work)
}

// hac runs the host hac against the fixture repo.
func (s *env) hac(args ...string) (int, string, string) {
	return s.cmd(s.bin, append([]string{"-C", s.repo}, args...)...)
}

func (s *env) cmd(name string, args ...string) (int, string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = s.repo, s.environ
	if s.cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: s.cred}
	}
	var o, eb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &eb
	err := cmd.Run()
	code := 0
	if err != nil {
		code = -1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			eb.WriteString(err.Error())
		}
	}
	return code, o.String(), eb.String()
}

// agent runs a shell script as the agent user inside the sandbox.
func (s *env) agent(script string) (int, string, string) {
	return s.hac("exec", "--", "bash", "-c", script)
}

func (s *env) compose(args ...string) (int, string, string) {
	return s.cmd("docker", append([]string{"compose", "-p", s.project, "-f", filepath.Join(s.repo, ".hac", "compose.yaml")}, args...)...)
}

func (s *env) upArgs(extra ...string) []string {
	args := []string{"up"}
	if s.prepared {
		args = append(args, "--build")
	}
	return append(args, extra...)
}

func requireUp(t *testing.T) {
	t.Helper()
	if !e.up {
		t.Fatal("sandbox is not up (TestUp failed)")
	}
}

type psEntry struct{ Service, State, Health string }

func (s *env) ps(t *testing.T) []psEntry {
	t.Helper()
	code, out, errOut := s.compose("ps", "--all", "--format", "json")
	if code != 0 {
		t.Fatalf("compose ps: %s", errOut)
	}
	var res []psEntry
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		var p psEntry
		if err := json.Unmarshal([]byte(line), &p); err != nil {
			t.Fatalf("compose ps line %q: %v", line, err)
		}
		res = append(res, p)
	}
	return res
}

// 1. hac up: every service healthy, every Envoy config valid.
func TestUp(t *testing.T) {
	code, out, errOut := e.hac(e.upArgs()...)
	if code != 0 {
		t.Fatalf("hac up: %d\n%s\n%s", code, out, errOut)
	}
	e.up = true
	for _, p := range e.ps(t) {
		if p.State != "running" || (p.Health != "" && p.Health != "healthy") {
			t.Errorf("%s: %s/%s", p.Service, p.State, p.Health)
		}
		if strings.HasPrefix(p.Service, "egress-") || strings.HasPrefix(p.Service, "tcp-") {
			if c, o, eo := e.compose("exec", "-T", p.Service, "envoy", "--mode", "validate", "-c", "/etc/envoy/envoy.yaml"); c != 0 {
				t.Errorf("envoy validate %s: %s%s", p.Service, o, eo)
			}
		}
	}
	// fake internet on the outside network
	e.fakenet = e.project + "-fakenet"
	up := filepath.Join(e.root, "e2e", "testdata", "upstream.yaml")
	if c, o, eo := e.cmd("docker", "run", "-d", "--name", e.fakenet, "--network", e.project+"_outside",
		"--network-alias", "allowed.test", "--network-alias", "denied.test", "--network-alias", "db.test",
		"-v", up+":/etc/envoy/envoy.yaml:ro", sandbox.EnvoyImage); c != 0 {
		t.Fatalf("fake internet: %s%s", o, eo)
	}
	time.Sleep(2 * time.Second)
}

// 2. The locked agent versions run behind the wrappers.
func TestAgentVersions(t *testing.T) {
	requireUp(t)
	b, err := os.ReadFile(filepath.Join(e.repo, "harness.lock"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := lock.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	for agent, bin := range map[string]string{"claude-code": "claude", "codex": "codex"} {
		code, out, errOut := e.hac("exec", "--", bin, "--version")
		if want := l.Agents[agent].Version; code != 0 || !strings.Contains(out, want) {
			t.Errorf("%s --version: %d %q %q, want %s", bin, code, out, errOut, want)
		}
	}
	if code, out, _ := e.hac("exec", "--", "printenv", "HAC_SANDBOX"); code != 0 || strings.TrimSpace(out) != "1" {
		t.Errorf("HAC_SANDBOX: %d %q", code, out)
	}
}

// 3. The agent reaches only its allowlist, only through its proxy.
func TestAgentNetwork(t *testing.T) {
	requireUp(t)
	if code, out, errOut := e.agent("curl -sf -p -x http://egress-agent:3128 http://allowed.test:443/"); code != 0 || out != "ok" {
		t.Errorf("allowed.test: %d %q %q", code, out, errOut)
	}
	_, out, _ := e.agent(`exec 3<>/dev/tcp/egress-agent/3128; printf 'CONNECT denied.test:443 HTTP/1.1\r\nHost: denied.test:443\r\n\r\n' >&3; timeout 5 cat <&3 || true`)
	if !strings.Contains(out, " 403") || !strings.Contains(out, "denied.test:443") || !strings.Contains(out, "agent") {
		t.Errorf("denied.test answer: %q", out)
	}
	if code, out, _ := e.agent("getent hosts allowed.test"); code == 0 {
		t.Errorf("allowed.test resolves in the agent: %q", out)
	}
	if code, _, _ := e.agent("timeout 5 bash -c '</dev/tcp/db.test/5432'"); code == 0 {
		t.Error("agent reached db.test:5432")
	}
}

// 4. The MCP reaches its own TCP destination and not the agent's proxy.
func TestMCPNetwork(t *testing.T) {
	requireUp(t)
	if code, out, errOut := e.compose("exec", "-T", "mcp-echo", "bash", "-c", "timeout 5 bash -c '</dev/tcp/db.test/5432'"); code != 0 {
		t.Errorf("mcp → db.test:5432: %d %s%s", code, out, errOut)
	}
	if code, out, _ := e.compose("exec", "-T", "mcp-echo", "getent", "hosts", "egress-agent"); code == 0 {
		t.Errorf("egress-agent resolves in the MCP: %q", out)
	}
}

// 5. The bridge serves the stdio MCP over streamable HTTP.
func TestBridge(t *testing.T) {
	requireUp(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}`
	code, out, errOut := e.agent("curl -s -i -X POST -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d '" +
		body + "' http://mcp-echo:8080/mcp")
	if code != 0 || !strings.Contains(out, " 200") || !strings.Contains(strings.ToLower(out), "mcp-session-id:") {
		t.Errorf("initialize: %d %q %q", code, out, errOut)
	}
}

// 6. Secrets reach only their MCP, as files.
func TestSecrets(t *testing.T) {
	requireUp(t)
	if code, out, errOut := e.compose("exec", "-T", "mcp-echo", "cat", "/run/hac/secrets/ECHO_TOKEN"); code != 0 || strings.TrimSpace(out) != echoToken {
		t.Errorf("mcp secret: %d %q %q", code, out, errOut)
	}
	if code, _, _ := e.agent("ls /run/hac/secrets"); code == 0 {
		t.Error("the agent sees /run/hac/secrets")
	}
	code, out, _ := e.compose("ps", "-q", "agent")
	if code != 0 {
		t.Fatal("compose ps -q agent")
	}
	_, insp, _ := e.cmd("docker", "inspect", strings.TrimSpace(out))
	if strings.Contains(insp, echoToken) {
		t.Error("docker inspect of the agent shows the secret")
	}
}

// 7. The agent works in its own clone: commits carry the host identity, files never reach the host.
func TestAgentWorksInClone(t *testing.T) {
	requireUp(t)
	if code, out, errOut := e.agent("git commit -q --allow-empty -m t && git log -1 --format='%an <%ae>'"); code != 0 || strings.TrimSpace(out) != "E2E Dev <dev@e2e.test>" {
		t.Errorf("commit: %d %q %q", code, out, errOut)
	}
	if code, _, errOut := e.agent("echo new > /workspace/src/new.txt"); code != 0 {
		t.Fatalf("write src/new.txt: %s", errOut)
	}
	if _, err := os.Stat(filepath.Join(e.repo, "src", "new.txt")); err == nil {
		t.Error("a file written by the agent appeared in the host working copy")
	}
	if code, _, errOut := e.agent("rm src/new.txt && git reset -q --hard host/main"); code != 0 {
		t.Fatalf("cleanup: %s", errOut)
	}
}

// 8. A new harness path on the host is drift: run refuses, up --accept-changes takes it.
// (Harness edits in the agent's clone: z_clone_test.go.)
func TestDrift(t *testing.T) {
	requireUp(t)
	if code, out, errOut := e.hac("drift"); code != 0 {
		t.Fatalf("drift before the change: %d\n%s%s", code, out, errOut)
	}
	if err := os.MkdirAll(filepath.Join(e.repo, "sub", ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.repo, "sub", ".claude", "settings.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if e.cred != nil {
		os.Chown(filepath.Join(e.repo, "sub"), int(e.cred.Uid), int(e.cred.Gid))
		os.Chown(filepath.Join(e.repo, "sub", ".claude"), int(e.cred.Uid), int(e.cred.Gid))
		os.Chown(filepath.Join(e.repo, "sub", ".claude", "settings.json"), int(e.cred.Uid), int(e.cred.Gid))
	}
	if code, out, _ := e.hac("drift"); code != 1 || !strings.Contains(out, "protected sub/.claude/settings.json") {
		t.Errorf("drift: %d %q", code, out)
	}
	if code, out, errOut := e.hac("run", "claude-code", "--", "--version"); code != 1 {
		t.Errorf("run on drift: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := e.hac(e.upArgs("--accept-changes")...); code != 0 {
		t.Fatalf("up --accept-changes: %d\n%s%s", code, out, errOut)
	}
	if code, out, errOut := e.hac("drift"); code != 0 {
		t.Errorf("drift after accept: %d\n%s%s", code, out, errOut)
	}
	// re-up recreates the agent with its managed config still mounted (review C2)
	if code, out, errOut := e.agent("test -s /etc/claude-code/managed-settings.json && claude --version"); code != 0 {
		t.Errorf("after re-up: %d %q %q", code, out, errOut)
	}
}

// 9. Registries are read-only through the sandbox CA (needs internet from containers).
func TestRegistry(t *testing.T) {
	if os.Getenv("HAC_E2E_INTERNET") != "1" {
		t.Skip("HAC_E2E_INTERNET=1 not set")
	}
	requireUp(t)
	if code, out, errOut := e.agent("curl -sf -o /dev/null -w '%{http_code}' https://registry.npmjs.org/left-pad"); code != 0 || out != "200" {
		t.Errorf("GET: %d %q %q", code, out, errOut)
	}
	if _, out, _ := e.agent("curl -s -X PUT -w ' %{http_code}' https://registry.npmjs.org/left-pad"); !strings.Contains(out, "read-only") || !strings.HasSuffix(out, " 403") {
		t.Errorf("PUT: %q", out)
	}
	if code, out, errOut := e.agent("npm view left-pad version"); code != 0 || strings.TrimSpace(out) == "" {
		t.Errorf("npm view: %d %q %q", code, out, errOut)
	}
}

// 10. Claude Desktop's path: ssh into the agent; forwarding is refused.
func TestSSH(t *testing.T) {
	requireUp(t)
	cfg := filepath.Join(e.work, "ssh_config")
	if err := os.WriteFile(cfg, []byte("Include "+filepath.Join(e.home, ".config", "hac", "ssh", "config.d", "*")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ssh := func(args ...string) (int, string, string) {
		return e.cmd("docker", append([]string{"run", "--rm", "--network", "host", "-v", e.work + ":" + e.work,
			"--user", fmt.Sprintf("%d:%d", e.uid, e.uid), "--entrypoint", "timeout", "docker.io/jenkins/ssh-agent:bookworm-jdk17", "30", "ssh", "-F", cfg, "-o", "BatchMode=yes"}, args...)...)
	}
	if code, out, errOut := ssh(e.project, "claude", "--version"); code != 0 || !strings.Contains(out, ".") {
		t.Errorf("ssh claude --version: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := ssh("-o", "ExitOnForwardFailure=yes", "-N", "-R", "0:localhost:1", e.project); code == 0 {
		t.Errorf("remote forwarding was allowed: %q %q", out, errOut)
	}
}

// 11. Q7: write speed on the dependency volume against the clone volume (logged, not asserted).
func TestVolumePerf(t *testing.T) {
	requireUp(t)
	for _, dir := range []string{"/workspace/node_modules/perf", "/workspace/tmp-clone"} {
		script := fmt.Sprintf("set -e; mkdir -p %[1]s; s=$(date +%%s%%N); for i in $(seq 5000); do head -c 1024 /dev/zero > %[1]s/f$i; done; e=$(date +%%s%%N); rm -rf %[1]s; echo $(( (e - s) / 1000000 ))", dir)
		code, out, errOut := e.agent(script)
		if code != 0 {
			t.Fatalf("%s: %s", dir, errOut)
		}
		ms, _ := strconv.Atoi(strings.TrimSpace(out))
		t.Logf("5000 x 1 KiB into %s: %d ms", dir, ms)
	}
}

// 12. down keeps named volumes; up comes back.
func TestDownUp(t *testing.T) {
	requireUp(t)
	if e.fakenet != "" {
		_ = exec.Command("docker", "rm", "-f", e.fakenet).Run()
		e.fakenet = ""
	}
	if code, out, errOut := e.hac("down"); code != 0 {
		t.Fatalf("down: %d %s%s", code, out, errOut)
	}
	if _, out, _ := e.cmd("docker", "ps", "-aq", "--filter", "label=com.docker.compose.project="+e.project); strings.TrimSpace(out) != "" {
		t.Errorf("containers left: %q", out)
	}
	if _, out, _ := e.cmd("docker", "volume", "ls", "-q", "--filter", "label=com.docker.compose.project="+e.project); !strings.Contains(out, "node-modules") {
		t.Errorf("node_modules volume gone: %q", out)
	}
	if code, out, errOut := e.hac(e.upArgs()...); code != 0 {
		t.Fatalf("second up: %d\n%s%s", code, out, errOut)
	}
}
