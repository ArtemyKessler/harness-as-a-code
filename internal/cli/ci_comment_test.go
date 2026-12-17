package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func commentDeps(t *testing.T, api string, pr bool) (Deps, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	ev := filepath.Join(dir, "event.json")
	if pr {
		os.WriteFile(ev, []byte(`{"pull_request":{"number":7}}`), 0o644)
	} else {
		os.WriteFile(ev, []byte(`{"ref":"refs/heads/main"}`), 0o644)
	}
	env := map[string]string{"GITHUB_TOKEN": "tok", "GITHUB_REPOSITORY": "acme/app", "GITHUB_API_URL": api,
		"GITHUB_EVENT_PATH": ev, "GITHUB_STEP_SUMMARY": filepath.Join(dir, "summary.md")}
	d := fakeDeps()
	d.Getenv = func(k string) string { return env[k] }
	return d, env
}

func planFile(t *testing.T, body string) string {
	p := filepath.Join(t.TempDir(), "plan.md")
	os.WriteFile(p, []byte(body), 0o644)
	return p
}

func TestCommentForkForbidden(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte("[]"))
			return
		}
		w.WriteHeader(403)
	}))
	defer srv.Close()
	d, env := commentDeps(t, srv.URL, true)
	code, out, e := runD(d, "ci", "comment", "--file", planFile(t, "<!-- hac-plan -->\n+ egress"))
	if code != 0 || !strings.Contains(out+e, "cannot comment (read-only token") {
		t.Fatalf("%d %s %s", code, out, e)
	}
	b, _ := os.ReadFile(env["GITHUB_STEP_SUMMARY"])
	if !strings.Contains(string(b), "+ egress") {
		t.Fatalf("summary %q", b)
	}
}

func TestCommentPushEventSummaryOnly(t *testing.T) {
	d, env := commentDeps(t, "http://127.0.0.1:1", false)
	if code, out, e := runD(d, "ci", "comment", "--file", planFile(t, "<!-- hac-plan -->\nx")); code != 0 {
		t.Fatalf("%d %s %s", code, out, e)
	}
	if b, _ := os.ReadFile(env["GITHUB_STEP_SUMMARY"]); !strings.Contains(string(b), "hac-plan") {
		t.Fatal("no summary")
	}
}

func TestCommentPostsAndSkipsNoChanges(t *testing.T) {
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte("[]"))
			return
		}
		posts++
		w.WriteHeader(201)
	}))
	defer srv.Close()
	d, _ := commentDeps(t, srv.URL, true)
	if code, _, e := runD(d, "ci", "comment", "--file", planFile(t, "<!-- hac-plan -->\nThe agent environment does not change.\n")); code != 0 || posts != 0 {
		t.Fatalf("no changes: %d posts=%d %s", code, posts, e)
	}
	if code, _, e := runD(d, "ci", "comment", "--file", planFile(t, "<!-- hac-plan -->\n+ x\n")); code != 0 || posts != 1 {
		t.Fatalf("changes: %d posts=%d %s", code, posts, e)
	}
}
