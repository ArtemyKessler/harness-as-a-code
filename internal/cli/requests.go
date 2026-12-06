package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/harnessmcp"
	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	"github.com/ArtemyKessler/harness-as-a-code/internal/plan"
	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// requestsDir and hostLog are where the sandbox files requests and the host journals decisions.
func requestsDir(dir string) string { return filepath.Join(dir, ".hac", "requests") }
func hostLog(dir string) string     { return filepath.Join(dir, ".hac", "logs", "host.jsonl") }

func (d Deps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d Deps) getenv(k string) string {
	if d.Getenv != nil {
		return d.Getenv(k)
	}
	return os.Getenv(k)
}

// decider names the human deciding: git user.name, else $USER.
func (d Deps) decider(dir string) string {
	if d.GitIdentity != nil {
		if n, _ := d.GitIdentity(dir); n != "" {
			return n
		}
	}
	return d.getenv("USER")
}

// hostEvent appends one host event to .hac/logs/host.jsonl.
func hostEvent(dir string, d Deps, name, body string, attrs map[string]any) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	res := audit.Resource{Project: sandbox.ProjectName(abs), LocalHash: localHash(dir)}
	if b, err := os.ReadFile(filepath.Join(dir, lock.FileName)); err == nil {
		res.LockHash = sha(b)
	}
	attrs["hac.event"], attrs["hac.source"] = name, "host"
	return audit.Append(hostLog(dir), audit.Event{Time: d.now().UTC(), Severity: "INFO", Body: body, Attributes: attrs}, res)
}

// fail prints a refusal and exits with code 1.
func fail(stderr io.Writer, format string, a ...any) error {
	fmt.Fprintf(stderr, "hac: "+format+"\n", a...)
	return exitError{ExitViolations}
}

func addRequests(root *cobra.Command, dir *string, d Deps, stdout, stderr io.Writer) {
	var all, asJSON bool
	cmd := &cobra.Command{
		Use: "requests", Short: "Harness change requests filed by agents",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			list, err := requests.Store{Dir: requestsDir(*dir)}.List()
			if err != nil {
				return err
			}
			var shown []*requests.Request
			for _, r := range list {
				if all || r.Status == requests.StatusPending {
					shown = append(shown, r)
				}
			}
			if asJSON {
				if shown == nil {
					shown = []*requests.Request{}
				}
				b, _ := json.MarshalIndent(shown, "", "  ")
				// the encoder leaves C1 and format characters raw (final review I4)
				fmt.Fprintln(stdout, requests.Sanitize(string(b)))
				return nil
			}
			if len(shown) == 0 {
				fmt.Fprintln(stdout, "No pending harness change requests.")
			}
			for _, r := range shown {
				fmt.Fprintln(stdout, requests.Sanitize(fmt.Sprintf("%s  %s  %s  %s", r.ID, r.Status, r.Layer, r.Title)))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "include applied and rejected requests")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")

	load := func(id string) (*requests.Request, error) {
		r, err := requests.Store{Dir: requestsDir(*dir)}.Load(id)
		if err != nil {
			return nil, fail(stderr, "%v", err)
		}
		// the request file is written in the sandbox's reach: check it again (spec §9.1)
		if ps := r.Validate(); len(ps) > 0 {
			return nil, fail(stderr, "request %s is malformed (refusing it):\n  %s", r.ID,
				requests.Sanitize(strings.Join(ps, "\n  ")))
		}
		return r, nil
	}
	cmd.AddCommand(&cobra.Command{
		Use: "show <id>", Short: "Show a request with its file diff and plan", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			r, err := load(args[0])
			if err != nil {
				return err
			}
			showRequest(stdout, *dir, d, r)
			return nil
		},
	})
	var reason string
	reject := &cobra.Command{
		Use: "reject <id> --reason <text>", Short: "Reject a request; the agent sees the reason", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if strings.TrimSpace(reason) == "" {
				return fmt.Errorf("--reason is required: the agent reads it with request_status")
			}
			r, err := load(args[0])
			if err != nil {
				return err
			}
			by := d.decider(*dir)
			if err := (requests.Store{Dir: requestsDir(*dir)}).Decide(r.ID, requests.StatusRejected,
				requests.Decision{At: d.now().UTC(), By: by, Reason: reason}); err != nil {
				return fail(stderr, "%v", err)
			}
			if err := hostEvent(*dir, d, audit.RequestRejected, "harness change request rejected",
				map[string]any{"hac.request_id": r.ID, "hac.by": by, "hac.reason": reason}); err != nil {
				fmt.Fprintln(stderr, "warning: journal:", err)
			}
			fmt.Fprintf(stdout, "request %s rejected\n", r.ID)
			return nil
		},
	}
	reject.Flags().StringVar(&reason, "reason", "", "why (shown to the agent)")
	cmd.AddCommand(reject)

	var yes, allowSensitive bool
	apply := &cobra.Command{
		Use: "apply <id>", Short: "Apply a request: a branch for the team layer, harness.local.yaml for the personal one",
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			r, err := load(args[0])
			if err != nil {
				return err
			}
			if r.Status != requests.StatusPending {
				return fail(stderr, "request %s already %s", r.ID, requests.Sanitize(r.Status))
			}
			if r.Layer == requests.Personal {
				return applyPersonal(*dir, d, r, yes, allowSensitive, stdout, stderr)
			}
			if r.Layer != requests.Team {
				return fail(stderr, "request %s: unknown layer %q", r.ID, requests.Sanitize(string(r.Layer)))
			}
			return applyTeam(*dir, d, r, stdout, stderr)
		},
	}
	apply.Flags().BoolVar(&yes, "yes", false, "apply a personal-layer request without asking")
	apply.Flags().BoolVar(&allowSensitive, "allow-sensitive", false,
		"apply a personal-layer request that changes secret sources or adds an MCP server with network or secrets")
	cmd.AddCommand(apply)
	root.AddCommand(cmd)
}

func showRequest(w io.Writer, dir string, d Deps, r *requests.Request) {
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	p("request %s  %s\n", r.ID, r.Status)
	p("title:  %s\nlayer:  %s\n", r.Title, r.Layer)
	p("agent:  %s (session %s), as stated by the agent\n", r.Agent, r.Session)
	p("filed:  %s\n", r.FiledAt.UTC().Format(time.RFC3339))
	if dc := r.Decision; dc != nil {
		p("decided: %s by %s", dc.At.UTC().Format(time.RFC3339), dc.By)
		if dc.Reason != "" {
			p(", reason: %s", dc.Reason)
		}
		if dc.Branch != "" {
			p(", branch %s", dc.Branch)
		}
		p("\n")
	}
	p("\nwhy:\n%s\n", indent(r.Why))
	p("\nalternatives tried:\n")
	for _, a := range r.Alternatives {
		p("  - %s\n", a)
	}
	c := r.Checklist
	p("\nchecklist:\n  necessary:    %s\n  duration:     %s\n  permissions:  %s\n  network:      %s\n  secrets:      %s\n  context:      %s\n  risks:        %s\n  verification: %s\n",
		c.Necessary, c.Duration, c.Permissions, c.Network, c.Secrets, c.Context, c.Risks, c.Verification)
	p("\nchanges:\n")
	fsys := os.DirFS(dir)
	if root, err := os.OpenRoot(dir); err == nil {
		fsys = root.FS()
	}
	for _, ch := range r.Changes {
		if err := requests.AllowedPath(r.Layer, ch.Path); err != nil {
			p("!! %s: %v (apply will refuse)\n", ch.Path, err)
		}
		old, _ := fs.ReadFile(fsys, ch.Path)
		if ch.Delete {
			b.WriteString(unifiedDiff(ch.Path, string(old), "", true, 2000))
		} else {
			b.WriteString(unifiedDiff(ch.Path, string(old), ch.Content, false, 2000))
		}
	}
	p("\nplan (environment after apply):\n%s", planAfter(dir, d, fsys, r))
	io.WriteString(w, requests.Sanitize(b.String()))
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n  ")
}

// planAfter is the plan of the declaration with the request applied against the current one.
func planAfter(dir string, d Deps, fsys fs.FS, r *requests.Request) string {
	var b bytes.Buffer
	curR, _, err := policy.Resolve(fsys)
	if err != nil {
		return "current declaration does not load: " + err.Error() + "\n"
	}
	over := harnessmcp.Overlay(fsys, r.Changes)
	newR, vs, err := policy.Resolve(over)
	if err != nil {
		return "proposed declaration does not load: " + err.Error() + "\n"
	}
	for _, v := range vs {
		fmt.Fprintln(&b, "violation:", v.String())
	}
	l, _ := readLock(dir)
	if l == nil {
		l = &lock.Lock{}
	} else if lvs, _ := lock.Verify(newR, over, l, d.HacVersion); len(lvs) > 0 {
		fmt.Fprintln(&b, "harness.lock must be regenerated after apply (hac lock)")
	}
	_, oldSnap, err := build(curR, fsys, l)
	if err != nil {
		return "current declaration does not render: " + err.Error() + "\n"
	}
	_, newSnap, err := build(newR, over, l)
	if err != nil {
		return "proposed declaration does not render: " + err.Error() + "\n"
	}
	plan.FormatText(&b, plan.Diff(oldSnap, newSnap), newSnap)
	return b.String()
}

// unifiedDiff is a line diff (LCS) with 3 lines of context, at most max output lines.
func unifiedDiff(path, old, new string, deleted bool, max int) string {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	a, b := split(old), split(new)
	var out []string
	to := "b/" + path
	if deleted {
		to = "/dev/null"
	}
	out = append(out, "--- a/"+path, "+++ "+to)
	ops := diffLines(a, b)
	const ctx = 3
	for i := 0; i < len(ops); i++ {
		if ops[i].kind != ' ' {
			continue
		}
		// keep context lines next to a change, collapse the rest
		near := false
		for j := max0(i-ctx, 0); j <= i+ctx && j < len(ops); j++ {
			if ops[j].kind != ' ' {
				near = true
				break
			}
		}
		if !near {
			ops[i].kind = '.'
		}
	}
	for i := 0; i < len(ops); i++ {
		if ops[i].kind == '.' {
			n := 0
			for i < len(ops) && ops[i].kind == '.' {
				n, i = n+1, i+1
			}
			i--
			out = append(out, fmt.Sprintf("@@ %d unchanged lines @@", n))
			continue
		}
		out = append(out, string(ops[i].kind)+ops[i].text)
	}
	if max > 0 && len(out) > max {
		rest := len(out) - max
		out = append(out[:max], fmt.Sprintf("… %d more lines", rest))
	}
	return strings.Join(out, "\n") + "\n"
}

func max0(a, b int) int {
	if a > b {
		return a
	}
	return b
}

type diffOp struct {
	kind byte // ' ', '-', '+'
	text string
}

// diffLines computes an LCS edit script; large inputs fall back to remove-all/add-all.
func diffLines(a, b []string) []diffOp {
	var ops []diffOp
	if len(a)*len(b) > 4_000_000 {
		for _, l := range a {
			ops = append(ops, diffOp{'-', l})
		}
		for _, l := range b {
			ops = append(ops, diffOp{'+', l})
		}
		return ops
	}
	n, m := len(a), len(b)
	lcs := make([][]int32, n+1)
	for i := range lcs {
		lcs[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{' ', a[i]})
			i, j = i+1, j+1
		case lcs[i+1][j] >= lcs[i][j+1]:
			ops = append(ops, diffOp{'-', a[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{'-', a[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{'+', b[j]})
	}
	return ops
}

// repoGit runs host git on the repository with git directories the host computed and
// no hooks or fsmonitor: the agent can write parts of .git, and apply must never run
// what it planted there (final review C1).
type repoGit struct {
	dir string
	env []string
}

// openRepoGit refuses a repository whose git layout points git elsewhere (a commondir file
// where none belongs) or whose git files differ from the baseline the human accepted at the
// last hac up.
func openRepoGit(dir string, d Deps) (*repoGit, error) {
	p, err := pathsFor(dir, d)
	if err != nil {
		return nil, err
	}
	hostFS := os.DirFS("/")
	gl, err := sandbox.ReadGitLayout(hostFS, filepath.ToSlash(p.root))
	if err != nil {
		return nil, err
	}
	stray := []string{filepath.Join(gl.CommonDir, "commondir")}
	if !gl.Worktree {
		stray = append(stray, filepath.Join(gl.GitDir, "commondir"))
	}
	for _, f := range stray {
		if _, err := os.Lstat(f); err == nil {
			return nil, fmt.Errorf("refusing to run git: %s exists and would point git at another directory; "+
				"the agent may have planted it: inspect and remove it, then run hac up", f)
		}
	}
	prev, err := loadBaseline(p.state)
	if err != nil {
		return nil, err
	}
	if prev != nil {
		cur, err := sandbox.GitBaseline(hostFS, gl)
		if err != nil {
			return nil, err
		}
		old := sandbox.Baseline{}
		for k, v := range prev {
			if strings.HasPrefix(k, ".git") {
				old[k] = v
			}
		}
		if changes := sandbox.Diff(old, cur); len(changes) > 0 {
			var b strings.Builder
			for _, c := range changes {
				fmt.Fprintf(&b, "\n  %s %s", c.Kind, c.Path)
			}
			return nil, fmt.Errorf("refusing to run git: git files changed since the last hac up "+
				"(the agent may have made them):%s\nreview them, then run hac up --accept-changes", b.String())
		}
	}
	return &repoGit{dir: p.root, env: []string{"GIT_DIR=" + gl.GitDir, "GIT_COMMON_DIR=" + gl.CommonDir}}, nil
}

// run runs git with extra env and optional stdin.
func (g *repoGit) run(env []string, stdin string, args ...string) (string, error) {
	c := exec.Command("git", append([]string{"-C", g.dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
	c.Env = append(append(os.Environ(), g.env...), env...)
	if stdin != "" {
		c.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// checkPaths re-checks a request on the host: allowed paths, no symlink on the way
// in the working copy or in HEAD's tree.
func checkPaths(dir string, g *repoGit, r *requests.Request) error {
	var bad []string
	for _, c := range r.Changes {
		if err := requests.AllowedPath(r.Layer, c.Path); err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", c.Path, err))
			continue
		}
		parts := strings.Split(c.Path, "/")
		for i := range parts {
			sub := strings.Join(parts[:i+1], "/")
			if fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(sub))); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
				bad = append(bad, fmt.Sprintf("%s: %s is a symlink", c.Path, sub))
				break
			}
			if g != nil {
				if out, err := g.run(nil, "", "ls-tree", "HEAD", "--", sub); err == nil && strings.HasPrefix(out, "120000 ") {
					bad = append(bad, fmt.Sprintf("%s: %s is a symlink in HEAD", c.Path, sub))
					break
				}
			}
		}
	}
	if len(bad) > 0 {
		return errors.New("request refused:\n  " + requests.Sanitize(strings.Join(bad, "\n  ")))
	}
	return nil
}

// commitMessage carries the request so the PR reviewer sees the agent's case.
func commitMessage(r *requests.Request) string {
	var b strings.Builder
	fmt.Fprintf(&b, "harness: %s\n\n%s\n\nAlternatives tried:\n", oneLine(r.Title), strings.TrimSpace(r.Why))
	for _, a := range r.Alternatives {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	c := r.Checklist
	fmt.Fprintf(&b, "\nChecklist:\n- necessary: %s\n- duration: %s\n- permissions: %s\n- network: %s\n- secrets: %s\n- context: %s\n- risks: %s\n- verification: %s\n",
		c.Necessary, c.Duration, c.Permissions, c.Network, c.Secrets, c.Context, c.Risks, c.Verification)
	fmt.Fprintf(&b, "\nFiled by %s (session %s), as stated by the agent.\n\nHarness-Request: %s\n", r.Agent, r.Session, r.ID)
	return requests.Sanitize(b.String())
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// applyTeam commits the request on a new branch harness/req-<id> from HEAD with git
// plumbing: the working copy, the index and the current branch are not touched.
func applyTeam(dir string, d Deps, r *requests.Request, stdout, stderr io.Writer) error {
	g, err := openRepoGit(dir, d)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if err := checkPaths(dir, g, r); err != nil {
		return fail(stderr, "%v", err)
	}
	head, err := g.run(nil, "", "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return fail(stderr, "%v", err)
	}
	branch := "harness/req-" + r.ID
	if _, err := g.run(nil, "", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		return fail(stderr, "branch %s already exists", branch)
	}
	tmp, err := os.MkdirTemp("", "hac-apply-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	if _, err := g.run(env, "", "read-tree", head); err != nil {
		return fail(stderr, "%v", err)
	}
	for _, c := range r.Changes {
		if c.Delete {
			if _, err := g.run(env, "", "update-index", "--force-remove", "--", c.Path); err != nil {
				return fail(stderr, "%v", err)
			}
			continue
		}
		f := filepath.Join(tmp, "blob")
		if err := os.WriteFile(f, []byte(c.Content), 0o600); err != nil {
			return err
		}
		sha, err := g.run(env, "", "hash-object", "-w", "--no-filters", "--", f)
		if err != nil {
			return fail(stderr, "%v", err)
		}
		if _, err := g.run(env, "", "update-index", "--add", "--cacheinfo", "100644,"+sha+","+c.Path); err != nil {
			return fail(stderr, "%v", err)
		}
	}
	tree, err := g.run(env, "", "write-tree")
	if err != nil {
		return fail(stderr, "%v", err)
	}
	commit, err := g.run(env, commitMessage(r), "commit-tree", tree, "-p", head, "-F", "-")
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if _, err := g.run(nil, "", "update-ref", "-m", "hac requests apply "+r.ID, "refs/heads/"+branch, commit, ""); err != nil {
		return fail(stderr, "%v", err)
	}
	by := d.decider(dir)
	if err := (requests.Store{Dir: requestsDir(dir)}).Decide(r.ID, requests.StatusApplied,
		requests.Decision{At: d.now().UTC(), By: by, Branch: branch}); err != nil {
		return fail(stderr, "branch %s created, but recording the decision failed: %v", branch, err)
	}
	if err := hostEvent(dir, d, audit.RequestApplied, "harness change request applied",
		map[string]any{"hac.request_id": r.ID, "hac.by": by, "hac.branch": branch, "hac.layer": string(r.Layer)}); err != nil {
		fmt.Fprintln(stderr, "warning: journal:", err)
	}
	fmt.Fprintf(stdout, "branch %s created; review: git switch %s && hac lock && hac plan; then push and open a PR\n", branch, branch)
	return nil
}

// applyPersonal writes harness.local.yaml after a policy check on the result and the
// human's confirmation (personal requests never weaken the team layer, spec §5.3).
func applyPersonal(dir string, d Deps, r *requests.Request, yes, allowSensitive bool, stdout, stderr io.Writer) error {
	if err := checkPaths(dir, nil, r); err != nil {
		return fail(stderr, "%v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	c := r.Changes[0] // Validate admits one harness.local.yaml, no duplicates
	fsys := root.FS()
	old, _ := fs.ReadFile(fsys, requests.LocalFile)
	// the whole diff and the plan: a cut would let filler hide the tail (final review I3)
	fmt.Fprint(stdout, requests.Sanitize(unifiedDiff(requests.LocalFile, string(old), c.Content, c.Delete, 0)))
	fmt.Fprint(stdout, requests.Sanitize(planAfter(dir, d, fsys, r)))
	newR, vs, err := policy.Resolve(harnessmcp.Overlay(fsys, r.Changes))
	if err != nil {
		return fail(stderr, "proposed harness.local.yaml does not load: %s", requests.Sanitize(err.Error()))
	} else if len(vs) > 0 {
		for _, v := range vs {
			fmt.Fprintln(stdout, requests.Sanitize(v.String()))
		}
		return fail(stderr, "request %s would break the harness policy; not applied", r.ID)
	}
	var oldLocal *spec.Harness
	if curR, _, err := policy.Resolve(fsys); err == nil {
		oldLocal = curR.Local
	}
	if s := sensitiveLocal(oldLocal, newR.Local); len(s) > 0 && !allowSensitive {
		return fail(stderr, "request %s %s; the policy allows it in the personal layer, but an agent asked for it: "+
			"read the plan above, then re-run with --allow-sensitive to apply", r.ID, requests.Sanitize(strings.Join(s, " and ")))
	}
	if !yes {
		if !d.TTY || d.Stdin == nil {
			return fail(stderr, "confirmation needed: run in a terminal or pass --yes")
		}
		fmt.Fprint(stdout, "apply to harness.local.yaml? [y/N] ")
		var answer string
		fmt.Fscanln(d.Stdin, &answer)
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			return fail(stderr, "not applied")
		}
	}
	target := filepath.Join(dir, requests.LocalFile)
	if c.Delete {
		if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	} else {
		mode := os.FileMode(0o644)
		if fi, err := os.Stat(target); err == nil {
			mode = fi.Mode().Perm()
		}
		if err := writeAtomic(target, []byte(c.Content)); err != nil {
			return err
		}
		if err := os.Chmod(target, mode); err != nil {
			return err
		}
	}
	by := d.decider(dir)
	if err := (requests.Store{Dir: requestsDir(dir)}).Decide(r.ID, requests.StatusApplied,
		requests.Decision{At: d.now().UTC(), By: by}); err != nil {
		return fail(stderr, "harness.local.yaml written, but recording the decision failed: %v", err)
	}
	if err := hostEvent(dir, d, audit.RequestApplied, "harness change request applied",
		map[string]any{"hac.request_id": r.ID, "hac.by": by, "hac.layer": string(r.Layer)}); err != nil {
		fmt.Fprintln(stderr, "warning: journal:", err)
	}
	fmt.Fprintf(stdout, "harness.local.yaml updated (request %s); run hac up to use it\n", r.ID)
	return nil
}

// sensitiveLocal names what a personal-layer change does that can move secrets out of the
// sandbox: new secret sources, or a personal MCP server (new or changed) with network or secrets.
func sensitiveLocal(old, cur *spec.Harness) []string {
	if old == nil {
		old = &spec.Harness{}
	}
	if cur == nil {
		cur = &spec.Harness{}
	}
	var out []string
	if len(cur.Secrets) > 0 && !reflect.DeepEqual(old.Secrets, cur.Secrets) {
		out = append(out, "changes secret sources")
	}
	names := slices.Sorted(maps.Keys(cur.MCP))
	for _, n := range names {
		m := cur.MCP[n]
		if (m.Network == nil || len(*m.Network) == 0) && len(m.Secrets) == 0 {
			continue
		}
		if o, ok := old.MCP[n]; ok && reflect.DeepEqual(o, m) {
			continue
		}
		out = append(out, fmt.Sprintf("adds MCP server %s with network or secrets", n))
	}
	return out
}
