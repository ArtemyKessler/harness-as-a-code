package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
)

// MaxBundleBytes caps the bundle of the agent's branches that hac fetch reads.
const MaxBundleBytes int64 = 2 << 30

var maxBundleBytes = MaxBundleBytes // tests lower it

var errTooLarge = errors.New("agent bundle larger than 2 GiB: fetch from the IDE or reduce history")

// agentRefNamespace is where hac fetch puts the agent's branches: refs/remotes/agent/* for the
// main working copy, refs/remotes/agent-<worktree>-<hash>/* for a worktree (each has its own sandbox).
func agentRefNamespace(g sandbox.GitLayout, root string) string {
	if !g.Worktree {
		return "agent"
	}
	// the compose project name: <slug>-<hash of the absolute path>, distinct per worktree
	return "agent-" + strings.TrimPrefix(sandbox.ProjectName(root), "hac-")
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

// fetchAgent brings the agent's branches to the host. The host never runs git on the agent's
// clone: it reads the branch list, and when the host lacks commits it takes a bundle of only
// those (falling back to all history), fsck's the pack in a quarantine repository and only
// then adds it to its objects. Refs move only under refs/remotes/<ns>/*, in one transaction;
// the working copy, index, HEAD and tags stay as they are.
func fetchAgent(ctx context.Context, dir string, d Deps, stdout, stderr io.Writer) error {
	p, err := pathsFor(dir, d)
	if err != nil {
		return err
	}
	return fetchAgentIn(ctx, dir, d, agentRunning(ctx, d, p), stdout, stderr)
}

func fetchAgentIn(ctx context.Context, dir string, d Deps, running bool, stdout, stderr io.Writer) error {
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
	if out, _ := g.run(nil, "", "config", "--get-regexp", `^remote\.`+regexp.QuoteMeta(ns)+`\.`); out != "" {
		return fmt.Errorf("a git remote named %s exists: hac keeps the agent's branches under refs/remotes/%s/*; rename the remote", ns, ns)
	}

	listing, err := d.Docker.Output(ctx, inClone(p, d, running, "for-each-ref", "--format=%(objectname):%(refname)", "refs/heads/")...)
	if err != nil {
		return fmt.Errorf("list the agent's branches: %w", err)
	}
	heads, err := parseHeads(g, string(listing))
	if err != nil {
		return err
	}
	if len(heads) == 0 {
		fmt.Fprintln(stdout, "no agent branches")
	}
	missing, err := missingCommits(g, heads)
	if err != nil {
		return err
	}
	if missing {
		if err := importBundle(ctx, d, p, g, gl, running); err != nil {
			return err
		}
		if still, err := missingCommits(g, heads); err != nil || still {
			return fmt.Errorf("agent bundle rejected: it lacks the commits the agent's branches point at")
		}
	}

	before, err := nsRefs(g, ns)
	if err != nil {
		return err
	}
	if err := recordAgentCommits(g, gl, ns, heads); err != nil {
		return err
	}
	var tx strings.Builder
	for name, sha := range heads {
		if before[name] != sha {
			fmt.Fprintf(&tx, "update refs/remotes/%s/%s %s\n", ns, name, sha)
		}
	}
	for name := range before {
		if _, ok := heads[name]; !ok {
			fmt.Fprintf(&tx, "delete refs/remotes/%s/%s\n", ns, name)
		}
	}
	if tx.Len() > 0 {
		if _, err := g.run(nil, tx.String(), "update-ref", "--stdin"); err != nil {
			return err
		}
	}
	var changed, flagged []string
	for _, name := range sortedKeys(union(before, heads)) {
		old, now := before[name], heads[name]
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
			if _, err := g.run(nil, "", "merge-base", "--is-ancestor", old, now); err != nil {
				fmt.Fprintf(stdout, "%s: rewritten (%s new commits)\n", label, n)
			} else {
				fmt.Fprintf(stdout, "%s: %s new commits\n", label, n)
			}
		}
		changed = append(changed, ns+"/"+name)
		if now == "" {
			continue
		}
		if files := sensitiveChanges(g, old, now); len(files) > 0 {
			flagged = append(flagged, files...)
			more := ""
			if len(files) > 10 {
				files, more = files[:10], fmt.Sprintf(" and %d more", len(files)-10)
			}
			fmt.Fprintf(stdout, "warning: %s changes harness or git hook files: %s%s; the host runs git hooks on commit, merge and checkout: review them before you merge or check out the branch\n",
				label, requests.Sanitize(strings.Join(files, ", ")), more)
		}
	}
	if len(changed) == 0 && len(heads) > 0 {
		fmt.Fprintf(stdout, "%s/*: up to date\n", ns)
	}
	attrs := map[string]any{"hac.refs": changed}
	if len(flagged) > 0 {
		attrs["hac.harness_files"] = flagged
	}
	return hostEvent(p.root, d, audit.AgentFetch, "agent branches fetched", attrs)
}

// sensitiveChanges lists the files that the agent's new commits on a branch (those after old
// and on no host branch or tag) change under protected paths (harness, agent configs, git hook
// managers) or under the host's own core.hooksPath when it points into the working tree.
func sensitiveChanges(g *repoGit, old, now string) []string {
	args := []string{"log", "--format=", "--name-only", "--no-renames", now, "--not", "--branches", "--tags"}
	if old != "" {
		args = append(args, old)
	}
	out, err := g.run(nil, "", args...)
	if err != nil || out == "" {
		return nil
	}
	// the host's own core.hooksPath (repoGit itself sets one on its command line)
	var hooks string
	origins, _ := g.run(nil, "", "config", "--show-origin", "--get-all", "core.hooksPath")
	for _, l := range strings.Split(origins, "\n") {
		if o, v, ok := strings.Cut(l, "\t"); ok && !strings.HasPrefix(o, "command line:") {
			hooks = v
		}
	}
	if filepath.IsAbs(hooks) || strings.HasPrefix(hooks, "~") {
		hooks = ""
	}
	if hooks != "" {
		hooks = path.Clean(filepath.ToSlash(hooks))
	}
	seen := map[string]bool{}
	var files []string
	for _, f := range strings.Split(out, "\n") {
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		hit := hooks != "" && hooks != "." && (f == hooks || strings.HasPrefix(f, hooks+"/"))
		for _, pat := range render.ProtectedPaths {
			if ok, _ := doublestar.Match(pat, f); ok {
				hit = true
				break
			}
		}
		if hit {
			files = append(files, f)
		}
	}
	slices.Sort(files)
	return files
}

// recordAgentCommits appends to the host's AgentCommitsFile the commits of the agent's branches
// that no human branch or tag, and no earlier fetch into ns, holds: the clone check never
// counts them as human-accepted, even once a local branch points at them.
func recordAgentCommits(g *repoGit, gl sandbox.GitLayout, ns string, heads map[string]string) error {
	if len(heads) == 0 {
		return nil
	}
	args := []string{"rev-list"}
	for _, sha := range heads {
		args = append(args, sha)
	}
	args = append(args, "--not", "--branches", "--tags", "--glob=refs/remotes/"+ns+"/*")
	ids, err := g.run(nil, "", args...)
	if err != nil || ids == "" {
		return err
	}
	f, err := os.OpenFile(filepath.Join(gl.CommonDir, incontainer.AgentCommitsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(ids + "\n"); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// parseHeads reads "<sha>:refs/heads/<name>" lines (':' cannot occur in a ref name) from the agent (untrusted): every name must
// be a valid branch name and every id a full object id.
func parseHeads(g *repoGit, listing string) (map[string]string, error) {
	heads := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(listing), "\n") {
		if l == "" {
			continue
		}
		sha, ref, ok := strings.Cut(l, ":")
		name, isHead := strings.CutPrefix(ref, "refs/heads/")
		if !ok || !isHead || (len(sha) != 40 && len(sha) != 64) || strings.Trim(sha, "0123456789abcdef") != "" {
			return nil, fmt.Errorf("unexpected branch listing from the agent: %s", requests.Sanitize(l))
		}
		if _, err := g.run(nil, "", "check-ref-format", "refs/remotes/agent/"+name); err != nil {
			return nil, fmt.Errorf("invalid agent branch name %s", requests.Sanitize(name))
		}
		heads[name] = sha
	}
	return heads, nil
}

// missingCommits: some head is not a commit in the host repository.
func missingCommits(g *repoGit, heads map[string]string) (bool, error) {
	if len(heads) == 0 {
		return false, nil
	}
	var in strings.Builder
	for _, sha := range heads {
		in.WriteString(sha + "^{commit}\n")
	}
	out, err := g.run(nil, in.String(), "cat-file", "--batch-check=%(objecttype)")
	if err != nil {
		return false, err
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "commit" {
			return true, nil
		}
	}
	return false, nil
}

// importBundle takes a bundle of the agent's branches (only what the host's branches lack, or
// all history when the host no longer has that base), checks it and adds its pack to the
// host's objects.
func importBundle(ctx context.Context, d Deps, p sandboxPaths, g *repoGit, gl sandbox.GitLayout, running bool) error {
	tmp, err := os.MkdirTemp("", "hac-fetch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "agent.bundle")
	for _, scope := range [][]string{{"--branches", "--not", "--remotes=host"}, {"--branches"}} {
		if err := makeBundle(ctx, d, p, running, file, scope); err != nil {
			return err
		}
		_, err = g.run(nil, "", "bundle", "verify", "-q", file)
		if err == nil {
			break
		}
		if !strings.Contains(err.Error(), "prerequisite") || len(scope) == 1 {
			return fmt.Errorf("agent bundle rejected: %s", requests.Sanitize(err.Error()))
		}
	}
	list, err := g.run(nil, "", "bundle", "list-heads", file)
	if err != nil {
		return fmt.Errorf("agent bundle rejected: %s", requests.Sanitize(err.Error()))
	}
	for _, l := range strings.Split(list, "\n") {
		if _, ref, _ := strings.Cut(l, " "); l != "" && !strings.HasPrefix(ref, "refs/heads/") {
			return fmt.Errorf("agent bundle rejected: it carries %s; only branches are taken", requests.Sanitize(ref))
		}
	}
	// quarantine: a bare repository borrowing the host's objects fsck's the pack
	q := filepath.Join(tmp, "q.git")
	if out, err := exec.Command("git", "init", "-q", "--bare", q).CombinedOutput(); err != nil {
		return fmt.Errorf("quarantine: %v: %s", err, out)
	}
	objects, err := filepath.Abs(filepath.Join(gl.CommonDir, "objects"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(q, "objects", "info", "alternates"), []byte(objects+"\n"), 0o644); err != nil {
		return err
	}
	pack, err := bundlePack(file)
	if err != nil {
		return err
	}
	defer pack.Close()
	ip := exec.CommandContext(ctx, "git", "--git-dir="+q, "-c", "core.hooksPath=/dev/null", "index-pack", "--strict", "--fix-thin", "--stdin")
	ip.Env = cleanGitEnv()
	ip.Stdin = pack
	var errb bytes.Buffer
	ip.Stderr = &errb
	if err := ip.Run(); err != nil {
		return fmt.Errorf("agent bundle rejected: %v: %s", err, requests.Sanitize(strings.TrimSpace(errb.String())))
	}
	if err := os.MkdirAll(filepath.Join(objects, "pack"), 0o755); err != nil {
		return err
	}
	packs, _ := filepath.Glob(filepath.Join(q, "objects", "pack", "pack-*.pack"))
	for _, pk := range packs {
		idx := strings.TrimSuffix(pk, ".pack") + ".idx"
		for _, f := range []string{pk, idx} { // the pack before its index: git uses a pack once its .idx exists
			if err := copyInto(f, filepath.Join(objects, "pack", filepath.Base(f))); err != nil {
				return err
			}
		}
	}
	return nil
}

// makeBundle writes a bundle of the clone's branches (scope: rev-list args) to file, capped.
func makeBundle(ctx context.Context, d Deps, p sandboxPaths, running bool, file string, scope []string) error {
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	var errb bytes.Buffer
	lw := &limitWriter{w: f, n: maxBundleBytes}
	runErr := d.Docker.Run(ctx, docker.IO{Stdout: lw, Stderr: &errb},
		inClone(p, d, running, append([]string{"bundle", "create", "-"}, scope...)...)...)
	if cerr := f.Close(); runErr == nil {
		runErr = cerr
	}
	if lw.over || errors.Is(runErr, errTooLarge) {
		return errTooLarge
	}
	if runErr != nil {
		return fmt.Errorf("bundle the agent's branches: %w: %s", runErr, requests.Sanitize(strings.TrimSpace(errb.String())))
	}
	return nil
}

// bundlePack opens a bundle file positioned at its pack (after the header's blank line).
func bundlePack(file string) (*os.File, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(f)
	var off int64
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			f.Close()
			return nil, errors.New("agent bundle rejected: no pack")
		}
		off += int64(len(line))
		if line == "\n" {
			break
		}
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func copyInto(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o444)
	if errors.Is(err, os.ErrExist) {
		return nil // the same pack name is the same content
	}
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// cleanGitEnv drops GIT_* variables that would point git at another repository.
func cleanGitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k == "GIT_DIR" || k == "GIT_COMMON_DIR" || k == "GIT_OBJECT_DIRECTORY" ||
			k == "GIT_ALTERNATE_OBJECT_DIRECTORIES" || k == "GIT_INDEX_FILE" || k == "GIT_WORK_TREE" {
			continue
		}
		env = append(env, kv)
	}
	return env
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
