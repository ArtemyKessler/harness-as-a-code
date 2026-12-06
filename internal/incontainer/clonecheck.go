package incontainer

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// HostRepoDir is where the host's common git directory is mounted read-only in the agent.
const HostRepoDir = "/host-repo"

// generatedPaths are written by hac on the host, never checked in the clone.
var generatedPaths = []string{".hac/**", ".devcontainer/hac/**"}

func matchAny(pats []string, p string) bool {
	for _, pat := range pats {
		if ok, _ := doublestar.Match(pat, p); ok {
			return true
		}
	}
	return false
}

// CheckClone returns the harness files in the agent's clone (ws) whose content the human never
// accepted: their blob is not reachable from the host repository's refs other than the agent
// refs that hac fetch writes (agent clone design §4.4). Nothing is cached: the agent can
// rewrite anything in its container.
func CheckClone(ctx context.Context, ws, hostRepo string, skip []string) ([]string, error) {
	var files, out []string
	err := filepath.WalkDir(ws, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(ws, p)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if rel == ".git" || slices.Contains(skip, rel) {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 && escapesDir(ws, p) {
			// WalkDir does not follow it; the agent reads harness files through it anyway
			out = append(out, rel)
			return nil
		}
		if matchAny(render.ProtectedPaths, rel) && !matchAny(generatedPaths, rel) {
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		slices.Sort(out)
		return out, nil
	}
	accepted, err := acceptedBlobs(ctx, hostRepo)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		sha, err := blobOf(ctx, ws, f)
		if err != nil {
			return nil, err
		}
		if !accepted[sha] {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out, nil
}

// escapesDir: p is a symlink to a directory outside ws (or one that cannot be resolved).
func escapesDir(ws, p string) bool {
	st, err := os.Stat(p)
	if err != nil || !st.IsDir() {
		return false
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return true
	}
	root, err := filepath.EvalSymlinks(ws)
	if err != nil {
		return true
	}
	r, err := filepath.Rel(root, real)
	return err != nil || !filepath.IsLocal(r)
}

// blobOf hashes a working-tree file as git would store it (a symlink is its target text).
func blobOf(ctx context.Context, ws, rel string) (string, error) {
	p := filepath.Join(ws, filepath.FromSlash(rel))
	c := exec.CommandContext(ctx, "git", "-C", ws, "hash-object", "--no-filters", "--stdin")
	if fi, err := os.Lstat(p); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		t, err := os.Readlink(p)
		if err != nil {
			return "", err
		}
		c.Stdin = strings.NewReader(t)
	} else {
		f, err := os.Open(p)
		if err != nil {
			return "", err
		}
		defer f.Close()
		c.Stdin = f
	}
	out, err := c.Output()
	if err != nil {
		return "", fmt.Errorf("hash %s: %w", rel, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// AgentCommitsFile, in the host's common git dir, lists (one id per line) the commits that hac
// fetch brought from the agent and that no human branch or tag held then. Only the host writes
// it; the agent sees it read-only under /host-repo.
const AgentCommitsFile = "hac-agent-commits"

// acceptedBlobs collects every blob that a harness path had in the human's own history: the
// commits of local branches and tags, minus the commits recorded in AgentCommitsFile. Other
// remotes do not count (anyone with push access, a forge MCP included, can write them), and a
// local branch made from an agent ref does not count until the human merges it with a commit
// of their own (git merge --no-ff) or commits the change themselves.
func acceptedBlobs(ctx context.Context, hostRepo string) (map[string]bool, error) {
	git := func(args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", append([]string{"--git-dir=" + hostRepo}, args...)...)
	}
	agent := map[string]bool{}
	if b, err := os.ReadFile(filepath.Join(hostRepo, AgentCommitsFile)); err == nil {
		for _, id := range strings.Fields(string(b)) {
			agent[id] = true
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	out := map[string]bool{}
	args := []string{"log", "--format=commit %H", "--raw", "--no-abbrev", "--no-renames", "--root", "-m", "--full-history", "--sparse",
		"--branches", "--tags", "--"}
	for _, p := range render.ProtectedPaths {
		args = append(args, ":(glob)"+p)
	}
	var stderr bytes.Buffer
	c := git(args...)
	c.Stderr = &stderr
	stdout, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := c.Start(); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	skip := false
	for sc.Scan() {
		if id, ok := strings.CutPrefix(sc.Text(), "commit "); ok {
			// -m repeats a merge's id once per parent, a "(from <parent>)" suffix after it
			id, _, _ = strings.Cut(id, " ")
			skip = agent[id]
			continue
		}
		// :100644 100644 <old> <new> M\t<path>
		f := strings.Fields(sc.Text())
		if !skip && len(f) >= 5 && strings.HasPrefix(f[0], ":") && strings.Trim(f[3], "0") != "" {
			out[f[3]] = true
		}
	}
	if err := c.Wait(); err != nil {
		return nil, fmt.Errorf("host history: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// CheckCloneErr is the refusal the agent wrapper prints (nil when paths is empty).
func CheckCloneErr(paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	return fmt.Errorf("hac: harness files in your clone were not made by the human:\n  %s\n"+
		"restore them (git restore / git checkout <path>) and file a change request with the harness MCP tool request_change",
		strings.Join(paths, "\n  "))
}
