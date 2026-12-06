//go:build unix

package incontainer

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
)

func gitEnv(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "Dev", "GIT_AUTHOR_EMAIL": "dev@example.com",
		"GIT_COMMITTER_NAME": "Dev", "GIT_COMMITTER_EMAIL": "dev@example.com", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_COUNT": "0"} {
		t.Setenv(k, v)
	}
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commit(t *testing.T, dir, file, content string) string {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755)
	os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644)
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-q", "-m", "c "+file)
	return mustGit(t, dir, "rev-parse", "HEAD")
}

// syncRig is a host repository and the agent's clone of it (remote host, upstream host/main).
func syncRig(t *testing.T) (host, clone string) {
	t.Helper()
	gitEnv(t)
	host, clone = t.TempDir(), filepath.Join(t.TempDir(), "clone")
	mustGit(t, host, "init", "-q", "-b", "main")
	commit(t, host, "a.txt", "1\n")
	out, err := exec.Command("git", "clone", "-q", "--origin", "host", host, clone).CombinedOutput()
	if err != nil {
		t.Fatal(string(out))
	}
	return host, clone
}

func TestSyncFastForwardsCleanBehind(t *testing.T) {
	host, clone := syncRig(t)
	want := commit(t, host, "b.txt", "2\n")
	r, err := Sync(context.Background(), clone)
	if err != nil || !r.FastForwarded || r.Behind != 1 || r.Branch != "main" {
		t.Fatalf("%+v %v", r, err)
	}
	if mustGit(t, clone, "rev-parse", "HEAD") != want {
		t.Fatal("not fast-forwarded")
	}
	if m := SyncMessage(r); m != "fast-forwarded main to host/main (1 commits)" {
		t.Fatal(m)
	}
}

func TestSyncDivergedOnlyReports(t *testing.T) {
	host, clone := syncRig(t)
	mine := commit(t, clone, "mine.txt", "x\n")
	commit(t, host, "b.txt", "2\n")
	r, err := Sync(context.Background(), clone)
	if err != nil || r.FastForwarded || r.Behind != 1 || mustGit(t, clone, "rev-parse", "HEAD") != mine {
		t.Fatalf("%+v %v", r, err)
	}
	if m := SyncMessage(r); !strings.HasPrefix(m, "host has 1 new commits on main (host/main); integrate them with git rebase or git merge") {
		t.Fatal(m)
	}
}

func TestSyncDirtyOnlyReports(t *testing.T) {
	host, clone := syncRig(t)
	commit(t, host, "b.txt", "2\n")
	os.WriteFile(filepath.Join(clone, "a.txt"), []byte("edited\n"), 0o644)
	before := mustGit(t, clone, "rev-parse", "HEAD")
	r, err := Sync(context.Background(), clone)
	if err != nil || r.FastForwarded || !r.Dirty || mustGit(t, clone, "rev-parse", "HEAD") != before {
		t.Fatalf("%+v %v", r, err)
	}
	if m := SyncMessage(r); !strings.HasSuffix(m, "(your working tree has uncommitted changes)") {
		t.Fatal(m)
	}
}

func TestSyncNothingNew(t *testing.T) {
	_, clone := syncRig(t)
	r, err := Sync(context.Background(), clone)
	if err != nil || SyncMessage(r) != "" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestSyncDetachedHead(t *testing.T) {
	host, clone := syncRig(t)
	mustGit(t, clone, "checkout", "-q", "--detach")
	commit(t, host, "b.txt", "2\n")
	r, err := Sync(context.Background(), clone)
	if err != nil || r.Behind != 0 || SyncMessage(r) != "" {
		t.Fatalf("%+v %v", r, err)
	}
}

func hookOut(t *testing.T, clone, event string, post func(audit.Event) error) (string, string, int) {
	t.Helper()
	var o, e bytes.Buffer
	code := SyncHook(context.Background(), clone, strings.NewReader(`{"hook_event_name":"`+event+`"}`), &o, &e, post)
	return o.String(), e.String(), code
}

func nopPost(audit.Event) error { return nil }

func TestSyncHookSeenOnce(t *testing.T) {
	host, clone := syncRig(t)
	commit(t, clone, "mine.txt", "x\n") // diverged: nothing is fast-forwarded, the message repeats
	commit(t, host, "b.txt", "2\n")
	if out, _, _ := hookOut(t, clone, "UserPromptSubmit", nopPost); out == "" {
		t.Fatal("first prompt: no context")
	}
	if out, _, _ := hookOut(t, clone, "UserPromptSubmit", nopPost); out != "" {
		t.Fatalf("second prompt repeated: %s", out)
	}
	commit(t, host, "c.txt", "3\n")
	if out, _, _ := hookOut(t, clone, "UserPromptSubmit", nopPost); !strings.Contains(out, "2 new commits") {
		t.Fatalf("new host commit not reported: %s", out)
	}
}

func TestSyncHookJSONShape(t *testing.T) {
	host, clone := syncRig(t)
	commit(t, host, "b.txt", "2\n")
	out, _, code := hookOut(t, clone, "SessionStart", nopPost)
	var v struct {
		H struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v.H.Event != "SessionStart" || v.H.Context == "" {
		t.Fatalf("%d %q", code, out)
	}
}

func TestSyncHookFailOpen(t *testing.T) {
	_, clone := syncRig(t)
	mustGit(t, clone, "remote", "set-url", "host", "/nonexistent/repo")
	var got []audit.Event
	out, errOut, code := hookOut(t, clone, "SessionStart", func(e audit.Event) error { got = append(got, e); return nil })
	if code != 0 || out != "" || errOut == "" || len(got) != 1 || got[0].Event() != audit.CloneSync || got[0].Attributes["hac.error"] == nil {
		t.Fatalf("%d %q %q %+v", code, out, errOut, got)
	}
}

// Untracked files (dependency volume mount points, seeded files) do not block a fast-forward;
// git itself refuses one that would overwrite them.
func TestSyncIgnoresUntracked(t *testing.T) {
	host, clone := syncRig(t)
	want := commit(t, host, "b.txt", "2\n")
	os.MkdirAll(filepath.Join(clone, "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(clone, "node_modules", "x", "i.js"), []byte("x"), 0o644)
	r, err := Sync(context.Background(), clone)
	if err != nil || !r.FastForwarded || r.Dirty {
		t.Fatalf("%+v %v", r, err)
	}
	if mustGit(t, clone, "rev-parse", "HEAD") != want {
		t.Fatal("not fast-forwarded")
	}
}
