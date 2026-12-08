//go:build e2e

package e2e

import (
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The host port exec.network allows (host.docker.internal), and the dev/real secret values.
const (
	hostPort = 15433
	devKey   = "dev-key-e2e-1"
	realKey  = "real-key-e2e-1"
)

// psqlDB runs SQL inside the db service over TCP with the password the agent got in DATABASE_URL,
// so a wrong generated password fails the query (the agent image has no psql).
func psqlDB(t *testing.T, sql string) (int, string) {
	t.Helper()
	code, out, errOut := e.hac("exec", "--", "printenv", "DATABASE_URL")
	if code != 0 {
		t.Fatalf("DATABASE_URL: %d %s %s", code, out, errOut)
	}
	u, err := url.Parse(strings.TrimSpace(out))
	if err != nil || u.Hostname() != "db" || u.Port() != "5432" {
		t.Fatalf("DATABASE_URL %q", out)
	}
	pw, _ := u.User.Password()
	c, o, eo := e.compose("exec", "-T", "-e", "PGPASSWORD="+pw, "db", "psql", "-h", "127.0.0.1", "-U", "postgres", "-d", "app", "-tAc", sql)
	return c, o + eo
}

// 34. A sandbox service: generated password, app_env, data volume, reset, forward, no egress.
func TestServicePostgres(t *testing.T) {
	requireUp(t)
	if c, out := psqlDB(t, "create table t(x int); insert into t values (42)"); c != 0 {
		t.Fatalf("create: %s", out)
	}
	// forward: 127.0.0.1:5434 in the agent container reaches db:5432
	if c, out, eo := e.agent(`exec 3<>/dev/tcp/127.0.0.1/5434 && echo open`); c != 0 || !strings.Contains(out, "open") {
		t.Errorf("forward: %d %s %s", c, out, eo)
	}
	// no published ports and only the internal service network
	c, out, _ := e.cmd("docker", "inspect", "-f", "{{json .NetworkSettings.Ports}} {{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}", e.project+"-db-1")
	if c != 0 || strings.Contains(out, "HostPort") || strings.TrimSpace(strings.SplitN(out, " ", 2)[1]) != e.project+"_svc-db" {
		t.Errorf("db container: %s", out)
	}
	c, out, _ = e.cmd("docker", "network", "inspect", "-f", "{{.Internal}}", e.project+"_svc-db")
	if c != 0 || strings.TrimSpace(out) != "true" {
		t.Errorf("svc-db internal: %s", out)
	}
	// data survives down/up, reset drops it
	if c, o, eo := e.hac("down"); c != 0 {
		t.Fatalf("down: %s %s", o, eo)
	}
	if c, o, eo := e.hac(e.upArgs()...); c != 0 {
		e.up = false
		t.Fatalf("up: %s %s", o, eo)
	}
	if c, out := psqlDB(t, "select x from t"); c != 0 || strings.TrimSpace(out) != "42" {
		t.Fatalf("after down/up: %d %s", c, out)
	}
	if c, o, eo := e.hac("reset", "db"); c != 0 {
		t.Fatalf("reset: %s %s", o, eo)
	}
	if c, out := psqlDB(t, "select x from t"); c == 0 || !strings.Contains(out, "does not exist") {
		t.Fatalf("after reset: %d %s", c, out)
	}
}

// 35. agent_env: the dev key reaches the agent, never the compose file or an MCP.
func TestAgentEnv(t *testing.T) {
	requireUp(t)
	if c, out, eo := e.hac("exec", "--", "printenv", "DEV_KEY"); c != 0 || strings.TrimSpace(out) != devKey {
		t.Fatalf("agent DEV_KEY: %d %q %s", c, out, eo)
	}
	compose, _ := os.ReadFile(e.repo + "/.hac/compose.yaml")
	if strings.Contains(string(compose), devKey) {
		t.Fatal("dev key in compose.yaml")
	}
	if c, out, _ := e.compose("exec", "-T", "mcp-echo", "printenv", "DEV_KEY"); c == 0 || strings.Contains(out, devKey) {
		t.Fatalf("MCP sees DEV_KEY: %s", out)
	}
}

// 36. hac exec --secrets: the real key only in the one-shot exec container, which alone reaches the host port.
func TestExecSecrets(t *testing.T) {
	requireUp(t)
	c, gw, _ := e.cmd("docker", "network", "inspect", "bridge", "-f", "{{(index .IPAM.Config 0).Gateway}}")
	if c != 0 {
		t.Fatalf("bridge gateway: %s", gw)
	}
	l, err := net.Listen("tcp", net.JoinHostPort(strings.TrimSpace(gw), strconv.Itoa(hostPort)))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			conn.Write([]byte("hello-from-host\n"))
			conn.Close()
		}
	}()
	code, out, errOut := e.hac("exec", "--secrets", "REAL_KEY", "--yes", "--", "printenv", "REAL_KEY")
	if code != 0 || strings.TrimSpace(out) != realKey {
		t.Fatalf("exec --secrets: %d %q %s", code, out, errOut)
	}
	if _, out, _ := e.hac("exec", "--", "printenv", "REAL_KEY"); strings.Contains(out, realKey) {
		t.Fatal("agent sees REAL_KEY")
	}
	dial := `exec 3<>/dev/tcp/host.docker.internal/` + strconv.Itoa(hostPort) + ` && head -1 <&3`
	if c, out, eo := e.hac("exec", "--secrets", "REAL_KEY", "--yes", "--", "bash", "-c", dial); c != 0 || !strings.Contains(out, "hello-from-host") {
		t.Errorf("exec to host: %d %s %s", c, out, eo)
	}
	if c, out, _ := e.agent("timeout 5 bash -c '" + dial + "'"); c == 0 || strings.Contains(out, "hello-from-host") {
		t.Errorf("agent reached the host: %s", out)
	}
}
