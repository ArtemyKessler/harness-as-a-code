package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const runningPS = `{"Service":"agent","State":"running","Health":"healthy"}`

func TestParseClaudeStatus(t *testing.T) {
	read := func(f string) []byte { b, _ := os.ReadFile(filepath.Join("testdata", "authstatus", f)); return b }
	if s := parseClaudeStatus(read("claude-logged-out.json")); s.LoggedIn || s.Raw != "" {
		t.Fatalf("%+v", s)
	}
	if s := parseClaudeStatus(read("claude-subscription.json")); !s.LoggedIn || s.Org != "3f1c0000-0000-4000-8000-000000000001" || s.Expires != "2027-01-05T10:00:00.000Z" {
		t.Fatalf("%+v", s)
	}
	if s := parseClaudeStatus([]byte("something \x1b[31mred\x1b[0m\nmore")); s.Raw == "" || strings.Contains(s.Raw, "\x1b") || strings.Contains(s.Raw, "more") {
		t.Fatalf("raw = %q", s.Raw)
	}
}

func TestParseCodexStatus(t *testing.T) {
	read := func(f string) []byte { b, _ := os.ReadFile(filepath.Join("testdata", "authstatus", f)); return b }
	if s := parseCodexStatus(read("codex-logged-out.txt")); s.LoggedIn {
		t.Fatalf("%+v", s)
	}
	if s := parseCodexStatus(read("codex-chatgpt.txt")); !s.LoggedIn {
		t.Fatalf("%+v", s)
	}
	if s := parseCodexStatus(read("codex-api-key.txt")); !s.LoggedIn {
		t.Fatalf("%+v", s)
	}
}

func TestLoginSubscriptionRunsNativeLogin(t *testing.T) {
	for agent, want := range map[string]string{
		"claude-code": "--user agent agent /usr/local/lib/hac/real/claude auth login",
		"codex":       "--user agent agent /usr/local/lib/hac/real/codex login --device-auth",
	} {
		s := newSbx(t, nil)
		s.dock.ps = runningPS
		code, out, e := s.run("login", agent)
		if code != 0 {
			t.Fatalf("%s: %d %s %s", agent, code, out, e)
		}
		if !s.dock.called(want) || !s.dock.called("hac auth repair "+agent) {
			t.Fatalf("%s calls %v", agent, s.dock.calls)
		}
		if agent == "codex" && !strings.Contains(out, "device code") {
			t.Fatalf("no device-code hint: %s", out)
		}
		evs := hostEvents(t, s.dir)
		if len(evs) == 0 || evs[len(evs)-1].Attributes["hac.event"] != "auth.login" {
			t.Fatalf("events %v", evs)
		}
	}
}

func TestLoginAPIKeyNoop(t *testing.T) {
	s := newSbx(t, map[string]string{"harness.local.yaml": sandboxLocal + "  OPENAI_KEY: { env: HAC_TEST_OPENAI }\nauth: { codex: { method: api_key, secret: OPENAI_KEY } }\n"})
	s.env["HAC_TEST_OPENAI"] = "sk-secret-1"
	s.dock.ps = runningPS
	code, out, _ := s.run("login", "codex")
	if code != 0 || !strings.Contains(out, "codex uses api_key from secret OPENAI_KEY (env); no login needed") {
		t.Fatalf("%d %s", code, out)
	}
	if s.dock.called(" exec ") {
		t.Fatalf("login ran a command: %v", s.dock.calls)
	}
}

func TestLoginNeedsSandbox(t *testing.T) {
	s := newSbx(t, nil)
	code, _, e := s.run("login", "claude-code")
	if code != 1 || !strings.Contains(e, "hac up") {
		t.Fatalf("%d %s", code, e)
	}
}

func TestStatusOrgMismatchWarns(t *testing.T) {
	s := newSbx(t, map[string]string{"harness.yaml": sandboxYAML + "auth_policy: { claude-code: { org: want-org } }\n"})
	s.run("lock")
	s.dock.ps = runningPS
	b, _ := os.ReadFile(filepath.Join("testdata", "authstatus", "claude-subscription.json"))
	s.dock.out = func(c string) ([]byte, bool, error) {
		if strings.Contains(c, "claude auth status") {
			return b, true, nil
		}
		return nil, false, nil
	}
	code, out, e := s.run("auth", "status", "claude-code")
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, e)
	}
	if !strings.Contains(out, "claude-code: subscription profile=default") || !strings.Contains(out, "signed in") || !strings.Contains(out, "2027-01-05") {
		t.Fatalf("out = %s", out)
	}
	if !strings.Contains(e, "signed in to 3f1c0000-0000-4000-8000-000000000001, auth_policy requires want-org") {
		t.Fatalf("stderr = %s", e)
	}
}

func TestStatusStoppedSandbox(t *testing.T) {
	s := newSbx(t, nil)
	code, out, _ := s.run("auth", "status")
	if code != 0 || !strings.Contains(out, "claude-code: subscription profile=default") || !strings.Contains(out, "codex: subscription profile=default") {
		t.Fatalf("%d %s", code, out)
	}
	if !strings.Contains(out, "sandbox not running") {
		t.Fatalf("out = %s", out)
	}
}

func TestLogoutRemovesVolume(t *testing.T) {
	s := newSbx(t, nil)
	s.dock.ps = runningPS
	code, out, e := s.run("logout", "codex", "--profile", "work")
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, e)
	}
	if !s.dock.called("volume rm hac-auth-codex-work") {
		t.Fatalf("calls %v", s.dock.calls)
	}
	if s.dock.called("codex logout") {
		t.Fatal("native logout ran for a profile the sandbox does not use")
	}
	s.dock.calls = nil
	if code, _, _ := s.run("logout", "codex"); code != 0 || !s.dock.called("/usr/local/lib/hac/real/codex logout") || !s.dock.called("volume rm hac-auth-codex-default") {
		t.Fatalf("calls %v", s.dock.calls)
	}
}

func TestLogoutVolumeInUse(t *testing.T) {
	s := newSbx(t, nil)
	s.dock.failOn = "volume rm"
	code, _, e := s.run("logout", "claude-code")
	if code != 1 || !strings.Contains(e, "hac down") {
		t.Fatalf("%d %s", code, e)
	}
}

func TestAuthEventsHaveNoSecret(t *testing.T) {
	s := newSbx(t, map[string]string{"harness.local.yaml": sandboxLocal + "  OPENAI_KEY: { env: HAC_TEST_OPENAI }\nauth: { codex: { method: api_key, secret: OPENAI_KEY } }\n"})
	s.env["HAC_TEST_OPENAI"] = "sk-secret-1"
	s.dock.ps = runningPS
	s.run("login", "codex")
	s.run("auth", "status")
	s.run("logout", "claude-code")
	b, _ := os.ReadFile(filepath.Join(s.dir, ".hac", "logs", "host.jsonl"))
	if len(b) == 0 || strings.Contains(string(b), "sk-secret-1") {
		t.Fatalf("log: %s", b)
	}
}
