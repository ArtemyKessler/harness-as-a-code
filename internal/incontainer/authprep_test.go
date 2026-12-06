//go:build unix

package incontainer

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func testAuthPaths(t *testing.T) AuthPaths {
	t.Helper()
	root := t.TempDir()
	p := AuthPaths{Home: filepath.Join(root, "home"), Volume: filepath.Join(root, "vol"), Run: filepath.Join(root, "run"), Real: filepath.Join(root, "real")}
	for _, d := range []string{p.Home + "/.claude", p.Home + "/.codex", p.Volume + "/claude-code", p.Volume + "/codex", p.Run} {
		os.MkdirAll(d, 0o755)
	}
	return p
}

func linkTarget(t *testing.T, link string) string {
	t.Helper()
	got, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("%s is not a symlink: %v", link, err)
	}
	return got
}

func TestRepairCredLinkNoop(t *testing.T) {
	p := testAuthPaths(t)
	link, target := p.CredFile("claude-code")
	os.Symlink(target, link)
	if err := RepairCredLink(link, target); err != nil || linkTarget(t, link) != target {
		t.Fatal(err)
	}
}

func TestRepairCredLinkMissingCreated(t *testing.T) {
	p := testAuthPaths(t)
	link, target := p.CredFile("codex")
	if err := RepairCredLink(link, target); err != nil || linkTarget(t, link) != target {
		t.Fatal(err)
	}
}

func TestRepairCredLinkNewerFileMoved(t *testing.T) {
	p := testAuthPaths(t)
	link, target := p.CredFile("claude-code")
	os.WriteFile(target, []byte("old"), 0o600)
	os.Chtimes(target, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	os.WriteFile(link, []byte("new"), 0o600) // the agent replaced the symlink by rename
	if err := RepairCredLink(link, target); err != nil {
		t.Fatal(err)
	}
	if linkTarget(t, link) != target {
		t.Fatal("link not restored")
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Fatalf("target = %q", b)
	}
	if st, _ := os.Stat(target); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestRepairCredLinkOlderFileDropped(t *testing.T) {
	p := testAuthPaths(t)
	link, target := p.CredFile("claude-code")
	os.WriteFile(link, []byte("stale"), 0o600)
	os.Chtimes(link, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	os.WriteFile(target, []byte("fresh"), 0o600) // another sandbox refreshed the token meanwhile
	if err := RepairCredLink(link, target); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "fresh" || linkTarget(t, link) != target {
		t.Fatalf("target = %q", b)
	}
}

func TestPrepareClaudeSetupToken(t *testing.T) {
	p := testAuthPaths(t)
	os.MkdirAll(p.Run+"/claude-code", 0o700)
	os.WriteFile(p.Run+"/claude-code/oauth_token", []byte("tok-1"), 0o600)
	env, err := PrepareAuth("claude-code", spec.AuthChoice{Method: "setup_token"}, p, nil)
	if err != nil || len(env) != 1 || env[0] != "CLAUDE_CODE_OAUTH_TOKEN=tok-1" {
		t.Fatalf("%v %v", env, err)
	}
}

func TestPrepareClaudeAPIKeyNoEnv(t *testing.T) {
	p := testAuthPaths(t)
	os.MkdirAll(p.Run+"/claude-code", 0o700)
	os.WriteFile(p.Run+"/claude-code/api_key", []byte("sk-1"), 0o600)
	env, err := PrepareAuth("claude-code", spec.AuthChoice{Method: "api_key"}, p, nil)
	if err != nil || len(env) != 0 {
		t.Fatalf("%v %v", env, err)
	}
}

func TestPrepareCodexAPIKey(t *testing.T) {
	p := testAuthPaths(t)
	link, target := p.CredFile("codex")
	os.Symlink(target, link)
	os.MkdirAll(p.Run+"/codex", 0o700)
	os.WriteFile(p.Run+"/codex/api_key", []byte("sk-2"), 0o600)
	var gotName string
	var gotIn []byte
	var gotArgs []string
	linkGone := false
	env, err := PrepareAuth("codex", spec.AuthChoice{Method: "api_key"}, p, func(name string, stdin []byte, args ...string) error {
		gotName, gotIn, gotArgs = name, stdin, args
		_, e := os.Lstat(link)
		linkGone = os.IsNotExist(e)
		return nil
	})
	if err != nil || len(env) != 0 {
		t.Fatalf("%v %v", env, err)
	}
	if gotName != filepath.Join(p.Real, "codex") || string(gotIn) != "sk-2" || strings.Join(gotArgs, " ") != "login --with-api-key" || !linkGone {
		t.Fatalf("run %s %q %v linkGone=%v", gotName, gotIn, gotArgs, linkGone)
	}
}

func TestPrepareCodexSubscriptionRestoresLink(t *testing.T) {
	p := testAuthPaths(t)
	link, target := p.CredFile("codex")
	os.WriteFile(link, []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-2"}`), 0o600) // as codex 0.174.0 writes it
	if _, err := PrepareAuth("codex", spec.AuthChoice{Method: "subscription", Profile: "default"}, p, nil); err != nil {
		t.Fatal(err)
	}
	if linkTarget(t, link) != target {
		t.Fatal("link not restored")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("the API key login went into the login volume")
	}
}

func TestPrepareMissingKey(t *testing.T) {
	p := testAuthPaths(t)
	_, err := PrepareAuth("claude-code", spec.AuthChoice{Method: "setup_token"}, p, nil)
	if err == nil || !strings.Contains(err.Error(), "hac up") {
		t.Fatalf("err = %v", err)
	}
}

func TestAuthKeyPrints(t *testing.T) {
	p := testAuthPaths(t)
	os.MkdirAll(p.Run+"/claude-code", 0o700)
	os.WriteFile(p.Run+"/claude-code/api_key", []byte("sk-1"), 0o600)
	var b bytes.Buffer
	if err := AuthKey("claude-code", p.Run, &b); err != nil || b.String() != "sk-1" {
		t.Fatalf("%q %v", b.String(), err)
	}
	if err := AuthKey("codex", p.Run, &b); err == nil {
		t.Fatal("missing key accepted")
	}
}

// Review I3: another project's agent shares the volume and may plant a symlink, dir or FIFO there.
func TestRepairCredLinkPlantedTargetSymlink(t *testing.T) {
	p := testAuthPaths(t)
	link, target := p.CredFile("codex")
	evil := filepath.Join(t.TempDir(), "tracked.txt")
	os.WriteFile(evil, []byte("project file"), 0o644)
	os.Symlink(evil, target)
	os.Symlink(target, link)
	if err := RepairCredLink(link, target); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(target); err == nil && st.Mode()&os.ModeSymlink != 0 {
		t.Fatal("planted symlink kept in the volume")
	}
	if b, _ := os.ReadFile(evil); string(b) != "project file" {
		t.Fatal("followed the planted link")
	}
}

func TestRepairCredLinkPlantedTargetDir(t *testing.T) {
	p := testAuthPaths(t)
	link, target := p.CredFile("claude-code")
	os.MkdirAll(filepath.Join(target, "x"), 0o755)
	if err := RepairCredLink(link, target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("planted dir kept")
	}
	if linkTarget(t, link) != target {
		t.Fatal("link not restored")
	}
}

// Review M3 (upgraded): a ChatGPT login may also carry an exchanged key; it is moved, not deleted.
func TestPrepareCodexChatGPTLoginWithKeyKept(t *testing.T) {
	p := testAuthPaths(t)
	link, target := p.CredFile("codex")
	os.WriteFile(link, []byte(`{"auth_mode":"chatgpt","OPENAI_API_KEY":"sk-exchanged","tokens":{}}`), 0o600)
	if _, err := PrepareAuth("codex", spec.AuthChoice{Method: "subscription", Profile: "default"}, p, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); !strings.Contains(string(b), "chatgpt") {
		t.Fatalf("ChatGPT login lost: %q", b)
	}
}
