package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const servicesYAML = sandboxYAML + `services:
  db:
    image: postgres:16
    env: {POSTGRES_PASSWORD: "${gen.pg_admin}"}
    ready: [pg_isready, -U, postgres]
    data: /var/lib/postgresql/data
generated: [pg_admin, owner]
app_env:
  DATABASE_URL: postgresql://o:${gen.owner}@db:5432/x
agent_env: [OPENAI_API_KEY]
`

const servicesLocal = sandboxLocal + "  OPENAI_API_KEY: { env: HAC_TEST_OPENAI }\n"

func servicesSbx(t *testing.T) *sbx {
	s := newSbx(t, map[string]string{"harness.yaml": servicesYAML, "harness.local.yaml": servicesLocal})
	s.env["HAC_TEST_OPENAI"] = "sk-dev-value-42"
	return s
}

func TestUpWritesDevEnv(t *testing.T) {
	s := servicesSbx(t)
	if code, out, errOut := s.run("up"); code != 0 {
		t.Fatalf("up %d\n%s\n%s", code, out, errOut)
	}
	for _, f := range []string{"agent.env", "exec.env", "svc-db.env"} {
		if _, err := os.Stat(filepath.Join(s.state, EnvDir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	c, _ := os.ReadFile(filepath.Join(s.dir, ".hac", "compose.yaml"))
	if !strings.Contains(string(c), "\n    db:\n") || strings.Contains(string(c), "sk-dev-value-42") {
		t.Fatal("compose: no db service, or a value")
	}
	if !s.dock.called("compose.yaml pull db") {
		t.Errorf("service image not pulled: %v", s.dock.calls)
	}
}

func TestUpServiceNotReady(t *testing.T) {
	s := servicesSbx(t)
	s.dock.failOn = "up -d --wait"
	s.dock.ps = `{"Service":"db","State":"running","Health":"unhealthy"}` + "\n" + `{"Service":"agent","State":"running","Health":"healthy"}`
	code, out, _ := s.run("up")
	if code == 0 || !strings.Contains(out, "service db is not ready") {
		t.Fatalf("code %d out %s", code, out)
	}
	if !s.dock.called("logs --tail 50 db") || s.dock.called("down --volumes") {
		t.Fatalf("calls %v", s.dock.calls)
	}
}

func TestResetService(t *testing.T) {
	s := servicesSbx(t)
	if code, out, _ := s.run("up"); code != 0 {
		t.Fatal(out)
	}
	s.dock.calls = nil
	if code, out, errOut := s.run("reset", "db"); code != 0 {
		t.Fatalf("reset %d %s %s", code, out, errOut)
	}
	want := []string{"rm -sf db", "volume rm ", "-svc-db", "up -d --wait db"}
	i := 0
	for _, c := range s.dock.calls {
		if i < len(want) && strings.Contains(c, want[i]) {
			i++
			if i == 2 && strings.Contains(c, want[2]) {
				i++
			}
		}
	}
	if i != len(want) {
		t.Fatalf("calls (matched %d): %v", i, s.dock.calls)
	}
	if code, out, errOut := s.run("reset", "nope"); code == 0 || !strings.Contains(out+errOut, "db") {
		t.Fatalf("unknown service accepted: %s", out)
	}
}

func TestDownVolumesRemovesGenerated(t *testing.T) {
	s := servicesSbx(t)
	if code, out, _ := s.run("up"); code != 0 {
		t.Fatal(out)
	}
	if code, out, errOut := s.run("down", "--volumes", "--force"); code != 0 {
		t.Fatalf("down %d %s %s", code, out, errOut)
	}
	for _, d := range []string{GeneratedDir, EnvDir} {
		if _, err := os.Stat(filepath.Join(s.state, d)); err == nil {
			t.Errorf("%s kept", d)
		}
	}
}

func TestUpAuditsAgentEnvNames(t *testing.T) {
	s := servicesSbx(t)
	if code, out, _ := s.run("up"); code != 0 {
		t.Fatal(out)
	}
	b, err := os.ReadFile(hostLog(s.dir))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "OPENAI_API_KEY") || strings.Contains(string(b), "sk-dev-value-42") {
		t.Fatalf("journal %s", b)
	}
}
