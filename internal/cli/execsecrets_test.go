package cli

import (
	"os"
	"strings"
	"testing"
)

const execYAML = sandboxYAML + `exec:
  secrets: [FACEIT_API_KEY, LEGACY_DATABASE_URL]
  network: [open.faceit.com]
`

const execLocal = sandboxLocal + "  FACEIT_API_KEY: { env: HAC_TEST_FACEIT }\n"

func execSbx(t *testing.T) *sbx {
	t.Helper()
	s := newSbx(t, map[string]string{"harness.yaml": execYAML, "harness.local.yaml": execLocal})
	s.env["HAC_TEST_FACEIT"] = "v-123"
	if code, out, e := s.run("up"); code != 0 {
		t.Fatalf("up: %s %s", out, e)
	}
	s.dock.calls = nil
	return s
}

func (s *sbx) composeRun() string {
	for _, c := range s.dock.calls {
		if strings.Contains(c, " run --rm") && strings.Contains(c, " exec ") {
			return c
		}
	}
	return ""
}

func TestExecSecretsUndeclared(t *testing.T) {
	s := execSbx(t)
	code, out, errOut := s.run("exec", "--secrets", "GITHUB_TOKEN", "--yes", "--", "env")
	if code == 0 || !strings.Contains(out+errOut, "GITHUB_TOKEN is not in exec.secrets") || s.composeRun() != "" {
		t.Fatalf("code %d %s %s", code, out, errOut)
	}
}

func TestExecSecretsMissingSource(t *testing.T) {
	s := execSbx(t)
	code, out, errOut := s.run("exec", "--secrets", "LEGACY_DATABASE_URL", "--yes", "--", "env")
	if code == 0 || !strings.Contains(out+errOut, "secrets.missing") || s.composeRun() != "" {
		t.Fatalf("code %d %s %s", code, out, errOut)
	}
}

func TestExecSecretsNoTTYDirty(t *testing.T) {
	s := execSbx(t)
	s.dock.out = func(c string) ([]byte, bool, error) {
		if strings.Contains(c, "status --porcelain") {
			return []byte(" M app.py\n"), true, nil
		}
		return nil, false, nil
	}
	code, out, errOut := s.run("exec", "--secrets", "FACEIT_API_KEY", "--", "env")
	if code != 1 || !strings.Contains(errOut, "uncommitted changes") || s.composeRun() != "" {
		t.Fatalf("code %d %s %s %v", code, out, errOut, s.dock.calls)
	}
}

func TestExecSecretsUnseenCommits(t *testing.T) {
	s := execSbx(t)
	s.dock.out = func(c string) ([]byte, bool, error) {
		if strings.Contains(c, "rev-list --count HEAD --not --remotes=host") {
			return []byte("2\n"), true, nil
		}
		return nil, false, nil
	}
	code, out, errOut := s.run("exec", "--secrets", "FACEIT_API_KEY", "--", "env")
	if code != 1 || !strings.Contains(errOut, "2 commit(s)") || strings.Contains(out, "commit") {
		t.Fatalf("code %d %s %s", code, out, errOut)
	}
}

func TestExecSecretsArgvHasNoValue(t *testing.T) {
	s := execSbx(t)
	code, out, errOut := s.run("exec", "--secrets", "FACEIT_API_KEY", "--yes", "--", "merlin-cs", "faceit", "elo")
	if code != 0 {
		t.Fatalf("code %d %s %s", code, out, errOut)
	}
	run := s.composeRun()
	if !strings.Contains(run, "-e FACEIT_API_KEY ") || !strings.HasSuffix(run, "exec merlin-cs faceit elo") {
		t.Fatalf("run %q", run)
	}
	for _, c := range s.dock.calls {
		if strings.Contains(c, "v-123") {
			t.Fatalf("value on argv: %s", c)
		}
	}
	if env := s.dock.envs[run]; len(env) != 1 || env[0] != "FACEIT_API_KEY=v-123" {
		t.Fatalf("env %v", env)
	}
}

func TestExecSecretsAudit(t *testing.T) {
	s := execSbx(t)
	if code, out, e := s.run("exec", "--secrets", "FACEIT_API_KEY", "--yes", "--", "true"); code != 0 {
		t.Fatal(out, e)
	}
	b, _ := os.ReadFile(hostLog(s.dir))
	if !strings.Contains(string(b), `"hac.secrets":"FACEIT_API_KEY"`) || strings.Contains(string(b), "v-123") {
		t.Fatalf("journal %s", b)
	}
}

func TestExecSecretsStdoutIsTheCommands(t *testing.T) {
	s := execSbx(t)
	_, out, _ := s.run("exec", "--secrets", "FACEIT_API_KEY", "--yes", "--", "true")
	if strings.TrimSpace(out) != "" {
		t.Fatalf("hac wrote to stdout: %q", out)
	}
}

// Final review I2: the agent cannot change the clone or read shared state while real secrets run.
func TestExecSecretsPausesAgent(t *testing.T) {
	s := execSbx(t)
	s.dock.ps = psHealthy
	s.dock.failOn = " run --rm"
	s.run("exec", "--secrets", "FACEIT_API_KEY", "--yes", "--", "true")
	pause, run, unpause := -1, -1, -1
	for i, c := range s.dock.calls {
		switch {
		case strings.HasSuffix(c, " pause agent"):
			pause = i
		case strings.Contains(c, " run --rm"):
			run = i
		case strings.HasSuffix(c, " unpause agent"):
			unpause = i
		}
	}
	if pause < 0 || !(pause < run && run < unpause) {
		t.Fatalf("pause %d run %d unpause %d: %v", pause, run, unpause, s.dock.calls)
	}
}
