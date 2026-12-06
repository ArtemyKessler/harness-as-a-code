package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
)

// MaxBundleBytes caps the bundle of the agent's branches that hac fetch reads.
const MaxBundleBytes int64 = 2 << 30

var maxBundleBytes = MaxBundleBytes // tests lower it

var errTooLarge = errors.New("agent bundle larger than 2 GiB: fetch from the IDE or reduce history")

// agentRefNamespace is where hac fetch puts the agent's branches: refs/remotes/agent/* for the
// main working copy, refs/remotes/agent-<worktree>/* for a worktree (each has its own sandbox).
func agentRefNamespace(g sandbox.GitLayout, root string) string {
	if !g.Worktree {
		return "agent"
	}
	return "agent-" + sandbox.VolumeSlug(filepath.Base(root))
}

// inClone is the docker command running git in the agent's clone: exec in the running agent
// container, otherwise a one-shot container on the workspace volume.
func inClone(p sandboxPaths, d Deps, running bool, gitArgs ...string) []string {
	user := fmt.Sprintf("%d:%d", d.UID, d.GID)
	var args []string
	if running {
		args = []string{"exec", "-T", "--user", user, "agent"}
	} else {
		args = []string{"run", "--rm", "--no-deps", "-T", "--user", user, "--entrypoint", "git", "agent"}
	}
	if running {
		args = append(args, "git")
	}
	args = append(append(args, "-C", render.Workspace), gitArgs...)
	return docker.Compose(p.project, p.compose, args...)
}

// limitWriter fails once more than n bytes were written, and remembers it: the writer
// side then dies of a broken pipe, which hides the reason.
type limitWriter struct {
	w    io.Writer
	n    int64
	over bool
}

func (l *limitWriter) Write(b []byte) (int, error) {
	if int64(len(b)) > l.n {
		l.over = true
		return 0, errTooLarge
	}
	l.n -= int64(len(b))
	return l.w.Write(b)
}

func agentRunning(ctx context.Context, d Deps, p sandboxPaths) bool {
	st, err := servicesState(ctx, d.Docker, p)
	return err == nil && st["agent"] == "running"
}

// fetchAgent brings the agent's branches to the host as a git bundle: the host never runs git
// on the agent's clone, and the bundle's objects are checked (fsck) before refs move. Only
// refs/remotes/<ns>/* change; the working copy, index and HEAD stay as they are.
func fetchAgent(ctx context.Context, dir string, d Deps, stdout, stderr io.Writer) error {
	p, err := pathsFor(dir, d)
	if err != nil {
		return err
	}
	g, err := openRepoGit(dir, d)
	if err != nil {
		return err
	}
	gl, err := sandbox.ReadGitLayout(os.DirFS("/"), filepath.ToSlash(p.root))
	if err != nil {
		return err
	}
	ns := agentRefNamespace(gl, p.root)

	tmp, err := os.MkdirTemp("", "hac-fetch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "agent.bundle")
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	var errb bytes.Buffer
	lw := &limitWriter{w: f, n: maxBundleBytes}
	runErr := d.Docker.Run(ctx, docker.IO{Stdout: lw, Stderr: &errb},
		inClone(p, d, agentRunning(ctx, d, p), "bundle", "create", "-", "--branches")...)
	if cerr := f.Close(); runErr == nil {
		runErr = cerr
	}
	if lw.over || errors.Is(runErr, errTooLarge) {
		return errTooLarge
	}
	if runErr != nil {
		if strings.Contains(errb.String(), "empty bundle") {
			fmt.Fprintln(stdout, "no agent branches")
			return nil
		}
		return fmt.Errorf("bundle the agent's branches: %w: %s", runErr, requests.Sanitize(strings.TrimSpace(errb.String())))
	}

	before, err := nsRefs(g, ns)
	if err != nil {
		return err
	}
	if _, err := g.run(nil, "", "bundle", "verify", "-q", file); err != nil {
		return fmt.Errorf("agent bundle rejected: %w", err)
	}
	if _, err := g.run(nil, "", "-c", "fetch.fsckObjects=true", "-c", "transfer.fsckObjects=true", "fetch", "-q",
		"--prune", "--no-recurse-submodules", "--no-write-fetch-head", file, "+refs/heads/*:refs/remotes/"+ns+"/*"); err != nil {
		return fmt.Errorf("agent bundle rejected: %w", err)
	}
	after, err := nsRefs(g, ns)
	if err != nil {
		return err
	}
	var changed []string
	for _, name := range sortedKeys(union(before, after)) {
		old, now := before[name], after[name]
		label := requests.Sanitize(ns + "/" + name)
		switch {
		case old == now:
			continue
		case old == "":
			fmt.Fprintf(stdout, "%s: new branch\n", label)
		case now == "":
			fmt.Fprintf(stdout, "%s: deleted\n", label)
		default:
			n, _ := g.run(nil, "", "rev-list", "--count", old+".."+now)
			fmt.Fprintf(stdout, "%s: %s new commits\n", label, n)
		}
		changed = append(changed, ns+"/"+name)
	}
	if len(changed) == 0 {
		fmt.Fprintf(stdout, "%s/*: up to date\n", ns)
	}
	return hostEvent(p.root, d, audit.AgentFetch, "agent branches fetched", map[string]any{"hac.refs": changed})
}

// nsRefs maps branch → commit under refs/remotes/<ns>/.
func nsRefs(g *repoGit, ns string) (map[string]string, error) {
	out, err := g.run(nil, "", "for-each-ref", "--format=%(refname) %(objectname)", "refs/remotes/"+ns+"/")
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		ref, obj, ok := strings.Cut(l, " ")
		if ok {
			m[strings.TrimPrefix(ref, "refs/remotes/"+ns+"/")] = obj
		}
	}
	return m, nil
}

func union(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// unsavedWork lists what hac down --volumes would destroy in the clone: uncommitted changes,
// stashes and commits only reachable from a detached HEAD (none of them reach a bundle).
// Dependency volumes (in-repo entries of volumes:) are left out: they are caches.
func unsavedWork(ctx context.Context, d Deps, p sandboxPaths, running bool, volumes []string) ([]string, error) {
	status := []string{"status", "--porcelain", "--", "."}
	for _, v := range volumes {
		if !strings.HasPrefix(v, "~/") {
			status = append(status, ":(exclude)"+path.Clean(v))
		}
	}
	checks := []struct {
		why  string
		args []string
	}{
		{"uncommitted changes in the agent's clone", status},
		{"stashed changes in the agent's clone", []string{"stash", "list"}},
		{"commits on a detached HEAD that no branch holds", []string{"rev-list", "HEAD", "--not", "--branches"}},
	}
	var out []string
	for _, c := range checks {
		b, err := d.Docker.Output(ctx, inClone(p, d, running, c.args...)...)
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(b)) > 0 {
			out = append(out, c.why)
		}
	}
	return out, nil
}

func addFetchCommand(root *cobra.Command, dir *string, d Deps, stdout, stderr io.Writer) {
	root.AddCommand(&cobra.Command{
		Use: "fetch", Short: "Fetch the agent's branches into refs/remotes/agent/* (the working copy is not touched)",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if err := fetchAgent(c.Context(), *dir, d, stdout, stderr); err != nil {
				fmt.Fprintln(stderr, "hac fetch:", err)
				return exitError{1}
			}
			return nil
		},
	})
}

// autoFetch fetches after run/up and before down; a failure only warns.
func autoFetch(ctx context.Context, dir string, d Deps, stdout, stderr io.Writer) {
	if err := fetchAgent(ctx, dir, d, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "warning: hac fetch failed: %v; run hac fetch\n", err)
	}
}
