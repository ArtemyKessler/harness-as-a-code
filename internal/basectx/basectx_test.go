package basectx

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "init.defaultBranch=main"}, args...)...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo makes a committed repository from files (path -> content; "->target" makes a symlink).
func newRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	gitT(t, dir, "init", "-q")
	for p, c := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(full), 0o755)
		if strings.HasPrefix(c, "->") {
			if err := os.Symlink(strings.TrimPrefix(c, "->"), full); err != nil {
				t.Fatal(err)
			}
			continue
		}
		os.WriteFile(full, []byte(c), 0o644)
	}
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "init")
	return dir
}

var base = map[string]string{
	"harness/runtime/Dockerfile":    "FROM debian\nCOPY scripts/ /opt/\n",
	"harness/runtime/.dockerignore": "data/\n",
	"harness/runtime/scripts/a.sh":  "echo a\n",
	"harness/runtime/data/big.bin":  "big\n",
	"src/main.go":                   "package main\n",
}

const df = "harness/runtime/Dockerfile"

func load(t *testing.T, repo string, src Source) *Context {
	t.Helper()
	c, err := Load(repo, df, src)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func with(m map[string]string, k, v string) map[string]string {
	out := map[string]string{}
	for a, b := range m {
		out[a] = b
	}
	out[k] = v
	return out
}

func TestHashStable(t *testing.T) {
	h1 := load(t, newRepo(t, base), Index).Hash()
	h2 := load(t, newRepo(t, base), Index).Hash()
	if h1 != h2 || !strings.HasPrefix(h1, "sha256:") || len(h1) != 71 {
		t.Fatalf("%s vs %s", h1, h2)
	}
	if h3 := load(t, newRepo(t, with(base, "harness/runtime/scripts/a.sh", "echo b\n")), Index).Hash(); h3 == h1 {
		t.Fatal("changed file, same hash")
	}
	if h4 := load(t, newRepo(t, with(base, "src/main.go", "package x\n")), Index).Hash(); h4 != h1 {
		t.Fatal("file outside the context changed the hash")
	}
}

func TestHashIgnoresWorktreeEOL(t *testing.T) {
	lf := newRepo(t, base)
	crlf := t.TempDir()
	gitT(t, crlf, "-c", "core.autocrlf=true", "clone", "-q", lf, ".")
	gitT(t, crlf, "config", "core.autocrlf", "true")
	b, _ := os.ReadFile(filepath.Join(crlf, filepath.FromSlash(df)))
	if !bytes.Contains(b, []byte("\r\n")) {
		t.Skip("git did not convert to CRLF on this platform")
	}
	c := load(t, crlf, Index)
	if c.Hash() != load(t, lf, Index).Hash() {
		t.Fatal("CRLF checkout hashes differently")
	}
	if d, err := c.Dirty(); err != nil || d {
		t.Fatalf("dirty=%v err=%v", d, err)
	}
}

func TestDockerignore(t *testing.T) {
	h := load(t, newRepo(t, base), Index).Hash()
	if h2 := load(t, newRepo(t, with(base, "harness/runtime/data/big.bin", "other\n")), Index).Hash(); h2 != h {
		t.Fatal("ignored file changed the hash")
	}
	c := load(t, newRepo(t, base), Index)
	var names []string
	for _, e := range c.Entries {
		names = append(names, e.Path)
	}
	if strings.Join(names, ",") != ".dockerignore,Dockerfile,scripts/a.sh" {
		t.Fatalf("entries: %v", names)
	}
	// .dockerignore that ignores everything still keeps Dockerfile and itself
	c = load(t, newRepo(t, with(base, "harness/runtime/.dockerignore", "*\n")), Index)
	if len(c.Entries) != 2 {
		t.Fatalf("entries: %+v", c.Entries)
	}
}

func TestExecBitFromGit(t *testing.T) {
	repo := newRepo(t, base)
	gitT(t, repo, "update-index", "--chmod=+x", "harness/runtime/scripts/a.sh")
	c := load(t, repo, Index)
	for _, e := range c.Entries {
		if e.Path == "scripts/a.sh" && e.Mode != 0o100755 {
			t.Fatalf("mode %o", e.Mode)
		}
	}
	hdrs := tarHeaders(t, c)
	if hdrs["scripts/a.sh"].Mode != 0o755 || hdrs["Dockerfile"].Mode != 0o644 {
		t.Fatalf("tar modes %o %o", hdrs["scripts/a.sh"].Mode, hdrs["Dockerfile"].Mode)
	}
}

func TestSymlinkEscape(t *testing.T) {
	_, err := Load(newRepo(t, with(base, "harness/runtime/x", "->../../../etc/passwd")), df, Index)
	if !errors.Is(err, ErrEscape) {
		t.Fatalf("err %v", err)
	}
	c := load(t, newRepo(t, with(base, "harness/runtime/x", "->scripts/a.sh")), Index)
	if h := tarHeaders(t, c)["x"]; h == nil || h.Typeflag != tar.TypeSymlink || h.Linkname != "scripts/a.sh" {
		t.Fatalf("symlink header %+v", h)
	}
}

func TestTooLarge(t *testing.T) {
	old := maxContext
	maxContext = 10
	defer func() { maxContext = old }()
	if _, err := Load(newRepo(t, base), df, Index); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err %v", err)
	}
}

func TestDirty(t *testing.T) {
	repo := newRepo(t, base)
	if d, _ := load(t, repo, Index).Dirty(); d {
		t.Fatal("clean repo dirty")
	}
	os.WriteFile(filepath.Join(repo, "harness/runtime/scripts/a.sh"), []byte("echo z\n"), 0o644)
	if d, _ := load(t, repo, Index).Dirty(); !d {
		t.Fatal("modified file not dirty")
	}
	gitT(t, repo, "checkout", "--", ".")
	os.WriteFile(filepath.Join(repo, "harness/runtime/scripts/new.sh"), []byte("x"), 0o644)
	if d, _ := load(t, repo, Index).Dirty(); !d {
		t.Fatal("untracked file not dirty")
	}
	os.Remove(filepath.Join(repo, "harness/runtime/scripts/new.sh"))
	os.WriteFile(filepath.Join(repo, "src/other.go"), []byte("x"), 0o644)
	if d, _ := load(t, repo, Index).Dirty(); d {
		t.Fatal("untracked file outside the context made it dirty")
	}
}

func TestWorkTreeMatchesIndexWhenClean(t *testing.T) {
	repo := newRepo(t, base)
	if load(t, repo, WorkTree).Hash() != load(t, repo, Index).Hash() {
		t.Fatal("clean worktree hash differs from index hash")
	}
	os.WriteFile(filepath.Join(repo, "harness/runtime/scripts/new.sh"), []byte("x"), 0o644)
	w := load(t, repo, WorkTree)
	if _, ok := tarHeaders(t, w)["scripts/new.sh"]; !ok {
		t.Fatal("untracked file missing from the worktree tar")
	}
}

func TestTarMatchesEntries(t *testing.T) {
	c := load(t, newRepo(t, base), Index)
	var buf bytes.Buffer
	if err := c.WriteTar(&buf); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&buf)
	i := 0
	for ; ; i++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		e := c.Entries[i]
		body, _ := io.ReadAll(tr)
		if h.Name != e.Path || !h.ModTime.Equal(zeroTime) || h.Uid != 0 || h.Gid != 0 {
			t.Fatalf("header %+v for %+v", h, e)
		}
		if want := base["harness/runtime/"+e.Path]; string(body) != want {
			t.Fatalf("%s: %q want %q", e.Path, body, want)
		}
	}
	if i != len(c.Entries) {
		t.Fatalf("%d tar entries, %d listed", i, len(c.Entries))
	}
}

func tarHeaders(t *testing.T, c *Context) map[string]*tar.Header {
	t.Helper()
	var buf bytes.Buffer
	if err := c.WriteTar(&buf); err != nil {
		t.Fatal(err)
	}
	out := map[string]*tar.Header{}
	tr := tar.NewReader(&buf)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = h
	}
}

func TestDirtyIgnoresDockerignored(t *testing.T) {
	repo := newRepo(t, base)
	os.WriteFile(filepath.Join(repo, "harness/runtime/data/big.bin"), []byte("changed\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "harness/runtime/data/scratch.tmp"), []byte("x"), 0o644)
	if d, err := load(t, repo, Index).Dirty(); err != nil || d {
		t.Fatalf("dockerignored changes made the context dirty: %v %v", d, err)
	}
	os.WriteFile(filepath.Join(repo, "harness/runtime/.dockerignore"), []byte("data/\nx\n"), 0o644)
	if d, _ := load(t, repo, Index).Dirty(); !d {
		t.Fatal("changed .dockerignore not dirty")
	}
}

// The hash joins records with \t and \n, so a path holding them could mimic two entries.
func TestLoadRejectsControlCharsInPaths(t *testing.T) {
	for _, name := range []string{"a\nb", "a\tb", "a\x01b"} {
		files := map[string]string{}
		for k, v := range base {
			files[k] = v
		}
		files["harness/runtime/scripts/"+name] = "x"
		_, err := Load(newRepo(t, files), df, Index)
		if err == nil || !strings.Contains(err.Error(), "control character") {
			t.Errorf("%q: %v", name, err)
		}
	}
	// outside the context it does not matter
	files := map[string]string{"src/a\nb": "x"}
	for k, v := range base {
		files[k] = v
	}
	if _, err := Load(newRepo(t, files), df, Index); err != nil {
		t.Fatal(err)
	}
}
