package resolve

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestNPM(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/@anthropic-ai%2fclaude-code" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"versions":{"2.0.0":{},"2.1.0":{}}}`))
	}))
	defer srv.Close()
	vs, err := NPM(srv.URL, srv.Client())("@anthropic-ai/claude-code")
	slices.Sort(vs)
	if err != nil || !slices.Equal(vs, []string{"2.0.0", "2.1.0"}) {
		t.Fatalf("%v %v", vs, err)
	}
	if _, err := NPM(srv.URL, srv.Client())("@openai/codex"); err == nil || !strings.Contains(err.Error(), "@openai/codex") {
		t.Fatalf("404: %v", err)
	}
}

func TestImages(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	img, err := random.Image(256, 1)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := name.ParseReference(u.Host + "/team/mcp:1")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ref, img); err != nil {
		t.Fatal(err)
	}
	want, _ := img.Digest()
	got, err := Images()(u.Host + "/team/mcp:1")
	if err != nil || got != want.String() {
		t.Fatalf("%s != %s (%v)", got, want, err)
	}
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q")
	_ = os.WriteFile(filepath.Join(repo, "SKILL.md"), []byte("skill"), 0o644)
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-qm", "init")
	gitRun(t, repo, "tag", "v1")
	want := gitRun(t, repo, "rev-parse", "v1^{commit}")

	resolve := Git(t.TempDir())
	var first string
	for i := 0; i < 2; i++ { // second call reuses the cache
		commit, h, err := resolve("file://"+repo, "v1")
		if err != nil || commit != want || !strings.HasPrefix(h, "sha256:") {
			t.Fatalf("run %d: %s %s %v", i, commit, h, err)
		}
		if i == 1 && h != first {
			t.Fatal("hash changed between runs")
		}
		first = h
	}
}

func TestGitHashIgnoresCheckoutConfig(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q")
	_ = os.WriteFile(filepath.Join(repo, "SKILL.md"), []byte("a\nb\n"), 0o644)
	_ = os.Mkdir(filepath.Join(repo, "dir"), 0o755)
	_ = os.Symlink("dir", filepath.Join(repo, "linkdir"))
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-qm", "init")
	gitRun(t, repo, "tag", "v1")
	c1, h1, err := Git(t.TempDir())("file://"+repo, "v1")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	c2, h2, err := Git(t.TempDir())("file://"+repo, "v1")
	if err != nil || c1 != c2 || h1 != h2 || !strings.HasPrefix(h1, "sha256:") {
		t.Fatalf("%s %s / %s %s / %v", c1, h1, c2, h2, err)
	}
}
