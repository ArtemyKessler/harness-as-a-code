//go:build unix

package incontainer

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("HAC_TEST_GITHOOK") == "1" && len(os.Args) > 2 && os.Args[1] == "git-hook" {
		os.Exit(GitHook(os.Args[2], os.Args[3:], os.Stdin, os.Stdout, os.Stderr))
	}
	if os.Getenv("HAC_TEST_AGENTEXEC") == "1" {
		dir := os.Getenv("HAC_TEST_DIR")
		DefaultAuthPaths = AuthPaths{Home: filepath.Join(dir, "home"), Volume: filepath.Join(dir, "vol"), Run: filepath.Join(dir, "run"), Real: filepath.Join(dir, "real")}
		err := AgentExec(filepath.Join(dir, "agent.lock"), filepath.Join(dir, "real"), "claude-code", []string{"30"},
			Poster(os.Getenv("HAC_AUDIT_URL")))
		os.Stderr.WriteString(err.Error())
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func TestAgentExecSecondFails(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "real"), 0o755)
	// the "agent" holds the lock by sleeping; it must also see HAC_SANDBOX=1
	os.WriteFile(filepath.Join(dir, "real", "claude"), []byte("#!/bin/sh\necho \"$HAC_SANDBOX\" > \"$(dirname \"$0\")/../sandbox\"\nexec sleep \"$1\"\n"), 0o755)
	first := exec.Command(os.Args[0])
	first.Env = append(os.Environ(), "HAC_TEST_AGENTEXEC=1", "HAC_TEST_DIR="+dir)
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	defer first.Process.Kill()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, _ := os.ReadFile(filepath.Join(dir, "sandbox")); strings.TrimSpace(string(b)) == "1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first agent did not start with HAC_SANDBOX=1")
		}
		time.Sleep(20 * time.Millisecond)
	}
	err := AgentExec(filepath.Join(dir, "agent.lock"), filepath.Join(dir, "real"), "codex", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "another agent session is running in this sandbox (claude-code pid ") ||
		!strings.Contains(err.Error(), "one agent per sandbox") {
		t.Fatalf("got %v", err)
	}
}

func TestAgentExecUnknownAgent(t *testing.T) {
	if err := AgentExec(filepath.Join(t.TempDir(), "l"), "/x", "cursor", nil, nil); err == nil || !strings.Contains(err.Error(), "cursor") {
		t.Fatal(err)
	}
}

// startAgent runs AgentExec in a child process whose fake agent records its environment.
func startAgent(t *testing.T, auditURL string) string {
	t.Helper()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "real"), 0o755)
	os.WriteFile(filepath.Join(dir, "real", "claude"), []byte("#!/bin/sh\necho \"$HAC_AGENT $HAC_SESSION\" > \"$(dirname \"$0\")/../env\"\necho \"$CLAUDE_CODE_OAUTH_TOKEN\" > \"$(dirname \"$0\")/../token\"\n"), 0o755)
	os.MkdirAll(filepath.Join(dir, "run", "claude-code"), 0o700)
	os.WriteFile(filepath.Join(dir, "run", "claude-code", "oauth_token"), []byte("tok-9"), 0o600)
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "HAC_TEST_AGENTEXEC=1", "HAC_TEST_DIR="+dir, "HAC_AUDIT_URL="+auditURL,
		"HAC_AGENTS=claude-code@2.1.0,codex@0.80.0", "HAC_LOCK_HASH=sha256:aa", "HAC_AUTH=claude-code=setup_token,codex=api_key")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("agent-exec: %v %s", err, out)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "env"))
	if tok, _ := os.ReadFile(filepath.Join(dir, "token")); strings.TrimSpace(string(tok)) != "tok-9" {
		t.Fatalf("CLAUDE_CODE_OAUTH_TOKEN = %q", tok)
	}
	return strings.TrimSpace(string(b))
}

func TestAgentExecSessionStart(t *testing.T) {
	var got string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.WriteHeader(204)
	}))
	defer s.Close()
	env := startAgent(t, s.URL)
	f := strings.Fields(env)
	if len(f) != 2 || f[0] != "claude-code" || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(f[1]) {
		t.Fatalf("agent env %q", env)
	}
	for _, want := range []string{`"event":"session.start"`, `"hac.agent":"claude-code"`, `"hac.agent_version":"2.1.0"`,
		`"hac.session":"` + f[1] + `"`, `"hac.lock_hash":"sha256:aa"`, `"hac.entry":"exec"`, `"hac.auth_method":"setup_token"`} {
		if !strings.Contains(got, want) {
			t.Errorf("session.start lacks %s: %s", want, got)
		}
	}
}

func TestAgentExecAuditDown(t *testing.T) {
	if env := startAgent(t, "http://127.0.0.1:1/audit"); !strings.HasPrefix(env, "claude-code ") {
		t.Fatalf("agent did not start: %q", env)
	}
}
