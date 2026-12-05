package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
)

func logsRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	logs := filepath.Join(dir, ".hac", "logs")
	os.MkdirAll(filepath.Join(logs, "proxy"), 0o755)
	w := &audit.Writer{Dir: logs, Res: audit.Resource{Project: "p"}, Now: func() time.Time { return time.Date(2026, 12, 6, 10, 0, 2, 0, time.UTC) }}
	w.Write(audit.Event{Severity: "INFO", Body: "Bash", Attributes: map[string]any{"hac.event": "tool.call", "hac.source": "sandbox", "hac.session": "s1", "hac.tool": "Bash"}})
	w.Now = func() time.Time { return time.Date(2026, 12, 6, 10, 0, 4, 0, time.UTC) }
	w.Write(audit.Event{Severity: "INFO", Body: "filed", Attributes: map[string]any{"hac.event": "request.filed", "hac.source": "harness", "hac.session": "s2"}})
	os.WriteFile(filepath.Join(logs, "proxy", "egress-agent.jsonl"), []byte(
		`{"authority":"denied.test:443","code":403,"flags":"-","method":"CONNECT","service":"agent","start_time":"2026-12-06T10:00:03.000Z","upstream":"-"}`+"\n"+
			"garbage line\n"), 0o644)
	audit.Append(filepath.Join(logs, "host.jsonl"), audit.Event{Time: time.Date(2026, 12, 6, 10, 0, 1, 0, time.UTC), Severity: "WARN",
		Body: "bypass \x1b[31m", Attributes: map[string]any{"hac.event": "host.bypass", "hac.source": "host"}}, audit.Resource{})
	return dir
}

func TestLogsMergesAndSorts(t *testing.T) {
	dir := logsRepo(t)
	code, out, e := run("-C", dir, "logs")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 4 {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	for i, want := range []string{"host host.bypass", "sandbox tool.call", "proxy proxy.denied", "harness request.filed"} {
		if !strings.Contains(lines[i], want) {
			t.Errorf("line %d = %q, want %q", i, lines[i], want)
		}
	}
	if !strings.HasPrefix(lines[1], "2026-12-06T10:00:02Z ") || !strings.Contains(lines[1], "hac.tool=Bash") ||
		!strings.Contains(lines[2], "hac.authority=denied.test:443") {
		t.Fatal(out)
	}
}

func TestLogsFilters(t *testing.T) {
	dir := logsRepo(t)
	if _, out, _ := run("-C", dir, "logs", "--event", "proxy.denied"); strings.Count(out, "\n") != 1 || !strings.Contains(out, "denied.test") {
		t.Fatal(out)
	}
	if _, out, _ := run("-C", dir, "logs", "--event", "tool.call", "--event", "request.filed"); strings.Count(out, "\n") != 2 {
		t.Fatal(out)
	}
	if _, out, _ := run("-C", dir, "logs", "--session", "s2"); strings.Count(out, "\n") != 1 || !strings.Contains(out, "request.filed") {
		t.Fatal(out)
	}
	if _, out, _ := run("-C", dir, "logs", "--since", "2026-12-06T10:00:03Z"); strings.Count(out, "\n") != 2 {
		t.Fatal(out)
	}
	_, out, _ := run("-C", dir, "logs", "--json", "--event", "tool.call")
	if _, _, err := audit.Parse([]byte(strings.TrimSpace(out))); err != nil {
		t.Fatalf("json: %v %s", err, out)
	}
	if code, _, _ := run("-C", dir, "logs", "--since", "yesterday"); code != ExitUsage {
		t.Fatal("bad --since accepted")
	}
}

func TestLogsSanitizes(t *testing.T) {
	_, out, _ := run("-C", logsRepo(t), "logs")
	if strings.Contains(out, "\x1b") || !strings.Contains(out, `bypass \u001b[31m`) {
		t.Fatalf("%q", out)
	}
}

func TestLogsMalformedLines(t *testing.T) {
	code, _, e := run("-C", logsRepo(t), "logs")
	if code != 0 || !strings.Contains(e, "1 malformed lines skipped") {
		t.Fatalf("code %d: %s", code, e)
	}
}

func TestGuardLogsBypass(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".hac"), 0o755)
	c := exec.Command("sh", "-c", guardCommand)
	c.Dir = dir
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HAC_ALLOW_HOST=1", `USER=ann"x\y`}
	out, err := c.CombinedOutput()
	if err != nil || strings.Contains(string(out), "continue") {
		t.Fatalf("%v %s", err, out)
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".hac", "logs", "host.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 1 {
		t.Fatalf("%q", b)
	}
	e, _, err := audit.Parse([]byte(lines[0]))
	if err != nil || e.Event() != audit.HostBypass || e.Source() != "host" || e.Attributes["hac.user"] != "annxy" ||
		time.Since(e.Time) > time.Minute {
		t.Fatalf("%v %+v", err, e)
	}
	// without .hac nothing is written and the session still continues
	other := t.TempDir()
	c = exec.Command("sh", "-c", guardCommand)
	c.Dir, c.Env = other, []string{"PATH=" + os.Getenv("PATH"), "HAC_ALLOW_HOST=1"}
	if out, err := c.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(other, ".hac")); err == nil {
		t.Fatal(".hac created")
	}
}

func TestGuardBlocksWithoutOverride(t *testing.T) {
	dir := t.TempDir()
	c := exec.Command("sh", "-c", guardCommand)
	c.Dir, c.Env = dir, []string{"PATH=" + os.Getenv("PATH")}
	out, _ := c.CombinedOutput()
	if !strings.Contains(string(out), `"continue":false`) {
		t.Fatal(string(out))
	}
	c = exec.Command("sh", "-c", guardCommand)
	c.Dir, c.Env = dir, []string{"PATH=" + os.Getenv("PATH"), "HAC_SANDBOX=1"}
	if out, _ := c.CombinedOutput(); len(out) != 0 {
		t.Fatal(string(out))
	}
}
