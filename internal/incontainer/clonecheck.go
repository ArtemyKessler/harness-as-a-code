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
	var files []string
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
		if matchAny(render.ProtectedPaths, rel) && !matchAny(generatedPaths, rel) {
			files = append(files, rel)
		}
		return nil
	})
	if err != nil || len(files) == 0 {
		return nil, err
	}
	accepted, err := acceptedBlobs(ctx, hostRepo)
	if err != nil {
		return nil, err
	}
	var out []string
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

// acceptedBlobs collects every blob that a harness path ever had in the human's history:
// all refs except refs/remotes/agent/* and refs/remotes/agent-*/*.
func acceptedBlobs(ctx context.Context, hostRepo string) (map[string]bool, error) {
	git := func(args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", append([]string{"--git-dir=" + hostRepo}, args...)...)
	}
	refsOut, err := git("for-each-ref", "--format=%(refname)").Output()
	if err != nil {
		return nil, fmt.Errorf("host refs: %w", err)
	}
	var refs []string
	for _, r := range strings.Fields(string(refsOut)) {
		if strings.HasPrefix(r, "refs/remotes/agent/") || strings.HasPrefix(r, "refs/remotes/agent-") {
			continue
		}
		refs = append(refs, r)
	}
	out := map[string]bool{}
	if len(refs) == 0 {
		return out, nil
	}
	args := append([]string{"log", "--format=", "--raw", "--no-abbrev", "--no-renames", "--root", "-m"}, refs...)
	args = append(args, "--")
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
	for sc.Scan() {
		// :100644 100644 <old> <new> M\t<path>
		f := strings.Fields(sc.Text())
		if len(f) >= 5 && strings.HasPrefix(f[0], ":") && strings.Trim(f[3], "0") != "" {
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
