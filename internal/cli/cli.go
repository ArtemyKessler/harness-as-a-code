// Package cli implements the hac command line.
package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/attest"
	"github.com/ArtemyKessler/harness-as-a-code/internal/basectx"
	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/importer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	resolvers "github.com/ArtemyKessler/harness-as-a-code/internal/lock/resolve"
	"github.com/ArtemyKessler/harness-as-a-code/internal/plan"
	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/claudecode"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/codex"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
	"github.com/ArtemyKessler/harness-as-a-code/internal/version"
)

// Exit codes.
const (
	ExitOK         = 0
	ExitViolations = 1
	ExitUsage      = 2
)

type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit %d", e.code) }

var renderers = map[string]func(*spec.Resolved, fs.FS) (render.FileSet, []render.Warning, error){
	claudecode.Agent: claudecode.Render,
	codex.Agent:      codex.Render,
}

// Deps are the outside-world dependencies of the CLI.
type Deps struct {
	Resolvers  lock.Resolvers
	HacVersion string

	// sandbox commands
	Docker      docker.Runner
	Home        string // user's home directory (ssh config)
	CacheHome   string // XDG cache home: per-sandbox state lives in <CacheHome>/hac/<project>
	GitCache    string // git object cache shared with hac lock
	UID, GID    int
	Rand        io.Reader
	Now         func() time.Time
	Getenv      func(string) string
	GitIdentity func(dir string) (name, email string)
	Stdin       io.Reader
	TTY         bool // stdin is a terminal
	// HostCmd runs a host command and returns its stdout (keychain secret sources).
	HostCmd func(ctx context.Context, name string, args ...string) ([]byte, error)
	GOOS    string
	// ImportRegistry answers package versions for hac import (nil: offline).
	ImportRegistry importer.Registry
	// Attest verifies a base image's attestation (attest.Verify).
	Attest func(ctx context.Context, ref, owner string) error
}

// Run executes hac with real resolvers and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	return RunWith(args, stdout, stderr, DefaultDeps())
}

// DefaultDeps are the real outside-world dependencies.
func DefaultDeps() Deps {
	home, _ := os.UserHomeDir()
	cacheHome := os.Getenv("XDG_CACHE_HOME")
	if cacheHome == "" {
		cacheHome = filepath.Join(home, ".cache")
	}
	userCache, err := os.UserCacheDir()
	if err != nil {
		userCache = os.TempDir()
	}
	return Deps{
		Resolvers: resolvers.Default(), HacVersion: version.Version, Attest: attest.Verify,
		Docker: docker.Exec(), Home: home, CacheHome: cacheHome, GitCache: filepath.Join(userCache, "hac", "git"),
		UID: os.Getuid(), GID: os.Getgid(), Rand: rand.Reader, Now: time.Now, Getenv: os.Getenv,
		GitIdentity: hostGitIdentity, Stdin: os.Stdin, TTY: isTerminal(os.Stdin),
		HostCmd: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).Output()
		},
		GOOS:           runtime.GOOS,
		ImportRegistry: importer.HTTPRegistry(&http.Client{Timeout: 20 * time.Second}, "", ""),
	}
}

// hostGitIdentity reads user.name and user.email as git on the host sees them (spec §7.1.1).
func hostGitIdentity(dir string) (string, string) {
	get := func(k string) string {
		out, err := exec.Command("git", "-C", dir, "config", "--get", k).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	return get("user.name"), get("user.email")
}

// RunWith executes hac with the given dependencies.
func RunWith(args []string, stdout, stderr io.Writer, d Deps) int {
	var dir string
	root := &cobra.Command{Use: "hac", Short: "Harness as Code for agentic development", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().StringVarP(&dir, "chdir", "C", ".", "repository root")
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetArgs(args)

	root.AddCommand(&cobra.Command{
		Use: "validate", Short: "Check the declaration, policies and harness.lock",
		RunE: func(*cobra.Command, []string) error {
			r, fsys, vs, err := resolve(dir)
			if err != nil {
				return err
			}
			l, err := readLock(dir)
			if err != nil {
				return err
			}
			if l == nil {
				vs = append(vs, spec.Violation{Rule: "lock.absent", Path: lock.FileName, Msg: "no harness.lock: run hac lock"})
			} else {
				lvs, warns := lock.Verify(r, fsys, l, d.HacVersion)
				vs = append(vs, lvs...)
				rvs, rwarns := verifyRuntime(dir, r, l)
				vs, warns = append(vs, rvs...), append(warns, rwarns...)
				for _, w := range warns {
					fmt.Fprintln(stderr, "warning:", w)
				}
			}
			return report(stdout, vs)
		},
	})

	var out string
	renderCmd := &cobra.Command{
		Use: "render", Short: "Render native agent configs and the plan snapshot",
		RunE: func(*cobra.Command, []string) error {
			r, fsys, vs, err := resolve(dir)
			if err != nil {
				return err
			}
			if err := report(stdout, vs); err != nil {
				return err
			}
			l, err := readLockOrWarn(dir, stderr)
			if err != nil {
				return err
			}
			files, snap, err := build(r, fsys, l)
			if err != nil {
				return err
			}
			if out == "" {
				out = filepath.Join(dir, ".hac", "render")
			}
			return writeRender(out, files, snap)
		},
	}
	renderCmd.Flags().StringVar(&out, "out", "", "output directory (default <repo>/.hac/render)")
	root.AddCommand(renderCmd)

	var asJSON bool
	var against string
	planCmd := &cobra.Command{
		Use: "plan", Short: "Show how the agent environment would change",
		RunE: func(*cobra.Command, []string) error {
			r, fsys, vs, err := resolve(dir)
			if err != nil {
				return err
			}
			if err := report(stdout, vs); err != nil {
				return err
			}
			l, err := readLockOrWarn(dir, stderr)
			if err != nil {
				return err
			}
			_, snap, err := build(r, fsys, l)
			if err != nil {
				return err
			}
			if against == "" {
				against = filepath.Join(dir, ".hac", "render", "snapshot.json")
			}
			var old plan.Snapshot
			if b, err := os.ReadFile(against); err == nil {
				if err := json.Unmarshal(b, &old); err != nil {
					return fmt.Errorf("%s: %w", against, err)
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			changes := plan.Diff(old, snap)
			if asJSON {
				return plan.FormatJSON(stdout, changes, snap)
			}
			plan.FormatText(stdout, changes, snap)
			return nil
		},
	}
	planCmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	planCmd.Flags().StringVar(&against, "against", "", "snapshot to compare with (default <repo>/.hac/render/snapshot.json)")
	root.AddCommand(planCmd)

	var upgrade bool
	var only string
	lockCmd := &cobra.Command{
		Use: "lock", Short: "Resolve and pin external artifacts into harness.lock",
		RunE: func(*cobra.Command, []string) error {
			r, fsys, vs, err := resolve(dir)
			if err != nil {
				return err
			}
			if err := report(stdout, vs); err != nil {
				return err
			}
			prev, err := readLock(dir)
			if err != nil && !upgrade {
				return err
			}
			opt := lock.Options{Upgrade: upgrade, HacVersion: d.HacVersion, Only: only,
				Warn: func(s string) { fmt.Fprintln(stderr, "warning:", s) }}
			if base := r.Team.Runtime.Base; base != "" {
				c, err := basectx.Load(dir, path.Clean(base), basectx.Index)
				if err != nil {
					return fmt.Errorf("runtime.base: %w", err)
				}
				if dirty, err := c.Dirty(); err != nil {
					return err
				} else if dirty {
					return fmt.Errorf("runtime.base: commit or stage the changes in %s first (the base image is built from the git index)", c.Dir)
				}
				opt.Runtime = &lock.RuntimeInput{Context: c.Hash()}
			}
			l, files, err := lock.Generate(r, fsys, prev, d.Resolvers, opt)
			if err != nil {
				return err
			}
			for _, p := range sortedKeys(files) {
				dst := filepath.Join(dir, filepath.FromSlash(p))
				if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
					return err
				}
				if err := writeAtomic(dst, files[p]); err != nil {
					return err
				}
				fmt.Fprintf(stdout, "wrote %s\n", p)
			}
			if err := writeAtomic(filepath.Join(dir, lock.FileName), l.Marshal()); err != nil {
				return err
			}
			plan.FormatText(stdout, plan.Diff(plan.Snapshot{Pins: plan.Pins(prev)}, plan.Snapshot{Pins: plan.Pins(l)}), plan.Snapshot{})
			return nil
		},
	}
	lockCmd.Flags().BoolVar(&upgrade, "upgrade", false, "re-resolve every pin to the newest allowed version")
	lockCmd.Flags().StringVar(&only, "only", "", `re-pin only this part and keep the rest of harness.lock ("runtime")`)
	root.AddCommand(lockCmd)

	root.AddCommand(&cobra.Command{
		Use: "version", Short: "Print the hac version and the runtime image it uses", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			fmt.Fprintf(stdout, "hac %s\nruntime image: %s\n", version.Version, version.RuntimeImage)
			return nil
		},
	})

	var withCI, attestCI, forceCI bool
	initCmd := &cobra.Command{
		Use: "init", Short: "Create a starter harness in this repository",
		RunE: func(*cobra.Command, []string) error {
			if withCI {
				return writeCIWorkflow(dir, d, attestCI, forceCI, stdout, stderr)
			}
			return initRepo(dir, stdout)
		},
	}
	initCmd.Flags().BoolVar(&withCI, "ci", false, "write only the GitHub Actions workflow "+workflowPath)
	initCmd.Flags().BoolVar(&attestCI, "attest", false, "with --ci: attest the base image (public repos or GitHub Enterprise Cloud)")
	initCmd.Flags().BoolVar(&forceCI, "force", false, "with --ci: overwrite an existing workflow")
	root.AddCommand(initCmd)

	var o upOpts
	upCmd := &cobra.Command{
		Use: "up", Short: "Build and start the sandbox from harness.yaml and harness.lock",
		RunE: func(c *cobra.Command, _ []string) error { return up(c.Context(), dir, d, o, stdout, stderr) },
	}
	upCmd.Flags().BoolVar(&o.build, "build", false, "build runtime.base locally instead of using the CI image")
	upCmd.Flags().BoolVar(&o.accept, "accept-changes", false, "accept harness path changes made since the last hac up")
	upCmd.Flags().BoolVar(&o.sshConfig, "ssh-config", false, "add an Include line for hac's ssh hosts to ~/.ssh/config without asking")
	root.AddCommand(upCmd)
	addSandboxCommands(root, &dir, d, stdout, stderr)
	addFetchCommand(root, &dir, d, stdout, stderr)
	addRequests(root, &dir, d, stdout, stderr)
	addLogs(root, &dir, d, stdout, stderr)

	authCmd := &cobra.Command{Use: "auth", Short: "Agent sign-in in the sandbox"}
	root.AddCommand(authCmd)

	addInContainer(root, stdout, stderr)
	addInContainerUnix(root, stdout, stderr)
	addAuthInContainer(authCmd, stdout)
	addAuthCommands(root, authCmd, &dir, d, stdout, stderr)
	addMCPCommands(root, &dir, d, stdout, stderr)
	addEgress(root, &dir, d, stdout, stderr)
	addImport(root, &dir, d, stdout, stderr)
	addCI(root, &dir, d, stdout, stderr)

	if err := root.Execute(); err != nil {
		var ee exitError
		if errors.As(err, &ee) {
			return ee.code
		}
		fmt.Fprintln(stderr, "hac:", err)
		return ExitUsage
	}
	return ExitOK
}

// resolve loads both layers, merges them and runs policies. err is a parse/usage failure.
func resolve(dir string) (*spec.Resolved, fs.FS, []spec.Violation, error) {
	// os.Root refuses symlinks that lead outside the repository, so host files can't leak into configs.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	fsys := root.FS()
	r, vs, err := policy.Resolve(fsys)
	if err != nil {
		return nil, nil, nil, err
	}
	return r, fsys, vs, nil
}

// verifyRuntime checks the runtime.base pin against the build context in the git index.
func verifyRuntime(dir string, r *spec.Resolved, l *lock.Lock) ([]spec.Violation, []string) {
	base := r.Team.Runtime.Base
	if base == "" {
		return nil, nil
	}
	c, err := basectx.Load(dir, path.Clean(base), basectx.Index)
	if err != nil {
		return []spec.Violation{{Rule: "runtime.context", Path: "runtime.base", Msg: err.Error()}}, nil
	}
	return lock.VerifyRuntime(r.Team, l, c.Hash())
}

func report(w io.Writer, vs []spec.Violation) error {
	for _, v := range vs {
		fmt.Fprintln(w, v.String())
	}
	if len(vs) > 0 {
		return exitError{ExitViolations}
	}
	return nil
}

// readLock returns nil, nil when harness.lock does not exist.
func readLock(dir string) (*lock.Lock, error) {
	b, err := os.ReadFile(filepath.Join(dir, lock.FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return lock.Parse(b)
}

func readLockOrWarn(dir string, stderr io.Writer) (*lock.Lock, error) {
	l, err := readLock(dir)
	if err == nil && l == nil {
		fmt.Fprintln(stderr, "hac: no harness.lock (run hac lock)")
	}
	return l, err
}

// writeAtomic replaces path only after the new content is fully written.
func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hac-lock-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func build(r *spec.Resolved, fsys fs.FS, l *lock.Lock) (map[string]render.FileSet, plan.Snapshot, error) {
	files := map[string]render.FileSet{}
	var warns []render.Warning
	agents := make([]string, 0, len(r.Effective.Agents))
	for a := range r.Effective.Agents {
		agents = append(agents, a)
	}
	slices.Sort(agents)
	for _, a := range agents {
		fset, w, err := renderers[a](r, fsys)
		if err != nil {
			return nil, plan.Snapshot{}, fmt.Errorf("render %s: %w", a, err)
		}
		files[a] = fset
		warns = append(warns, w...)
	}
	for _, w := range r.Warnings {
		warns = append(warns, render.Warning{Agent: "hac", Feature: "load", Msg: w})
	}
	return files, plan.Build(r, files, warns, fsys, l), nil
}

func writeRender(out string, files map[string]render.FileSet, snap plan.Snapshot) error {
	entries, err := os.ReadDir(out)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(entries) > 0 {
		if _, err := os.Stat(filepath.Join(out, "snapshot.json")); err != nil {
			return fmt.Errorf("%s is not empty and was not written by hac render; refusing to overwrite", out)
		}
	}
	for agent := range renderers {
		if err := os.RemoveAll(filepath.Join(out, agent)); err != nil {
			return err
		}
	}
	for agent, fset := range files {
		for p, b := range fset {
			dst := filepath.Join(out, agent, filepath.FromSlash(strings.TrimPrefix(p, "/")))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(dst, b, 0o644); err != nil {
				return err
			}
		}
	}
	return os.WriteFile(filepath.Join(out, "snapshot.json"), render.JSON(snap), 0o644)
}

func initRepo(dir string, stdout io.Writer) error {
	hooksDoc := initGuardDoc()
	files := map[string][]byte{
		"harness.yaml":          []byte(initHarness),
		"harness/rules/.keep":   nil,
		".claude/settings.json": hooksDoc,
		".codex/hooks.json":     hooksDoc,
	}
	for p := range files {
		if _, err := os.Stat(filepath.Join(dir, p)); err == nil {
			return fmt.Errorf("%s already exists; not overwriting", p)
		}
	}
	for p, b := range files {
		dst := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
	}
	gi := filepath.Join(dir, ".gitignore")
	existing, _ := os.ReadFile(gi)
	var add []string
	for _, line := range []string{"harness.local.yaml", ".hac/", ".devcontainer/hac/"} {
		if !slices.Contains(strings.Split(string(existing), "\n"), line) {
			add = append(add, line)
		}
	}
	if len(add) > 0 {
		prefix := ""
		if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
			prefix = "\n"
		}
		f, err := os.OpenFile(gi, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := f.WriteString(prefix + strings.Join(add, "\n") + "\n"); err != nil {
			return err
		}
	}
	fmt.Fprint(stdout, codeownersHint)
	return nil
}
