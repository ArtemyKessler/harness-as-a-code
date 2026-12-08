package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
)

// DriftItem is one way the sandbox differs from the declaration, lock or last hac up.
type DriftItem struct{ Kind, Path, Msg string } // Kind: generated | protected | lock | sandbox | clone

func (i DriftItem) String() string { return fmt.Sprintf("%s %s: %s", i.Kind, i.Path, i.Msg) }

var errNotUp = errors.New("sandbox is not up: run hac up")

// drift re-renders everything offline and compares it with the files on disk, the state
// recorded by hac up and the running containers (spec §6 hac drift).
func drift(ctx context.Context, dir string, d Deps, stdout io.Writer) ([]DriftItem, *State, sandboxPaths, error) {
	p, err := pathsFor(dir, d)
	if err != nil {
		return nil, nil, p, err
	}
	st, err := loadState(p.state)
	if err != nil {
		return nil, nil, p, err
	}
	if st == nil {
		return nil, nil, p, errNotUp
	}
	var items []DriftItem
	pr, err := prepare(dir, d, upOpts{build: st.LocalBuild}, stdout, func(ref string) ([]string, error) {
		c, ok := st.ImageCommands[ref]
		if !ok {
			return nil, fmt.Errorf("image %s was not part of the last hac up", ref)
		}
		return c, nil
	})
	if err != nil {
		var ee exitError
		if errors.As(err, &ee) {
			return []DriftItem{{"lock", "harness", "declaration, policies or harness.lock fail (see above)"}}, st, p, nil
		}
		return nil, nil, p, err
	}
	gen := map[string][]byte{}
	for rel, b := range pr.gen {
		gen[rel] = b
	}
	for agent, fset := range pr.render {
		for cp, b := range fset {
			gen[".hac/render/"+agent+cp] = b
		}
	}
	gen[".hac/render/snapshot.json"] = render.JSON(pr.snapshot)
	for _, rel := range sortedKeys(gen) {
		disk, err := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(rel)))
		if err != nil {
			items = append(items, DriftItem{"generated", rel, "missing"})
		} else if !bytes.Equal(disk, gen[rel]) {
			items = append(items, DriftItem{"generated", rel, "differs from the declaration (edited by hand or stale)"})
		}
	}
	if sha(pr.lockBytes) != st.LockHash {
		items = append(items, DriftItem{"lock", "harness.lock", "changed since hac up"})
	}
	for _, c := range sandbox.Diff(st.Baseline, pr.baseline) {
		items = append(items, DriftItem{"protected", c.Path, c.Kind})
	}
	running, err := servicesState(ctx, d.Docker, p)
	if err != nil {
		return nil, nil, p, err
	}
	for _, svc := range expectedServices(pr) {
		switch s, ok := running[svc]; {
		case !ok:
			items = append(items, DriftItem{"sandbox", svc, "not running"})
		case s != "running":
			items = append(items, DriftItem{"sandbox", svc, s})
		}
	}
	if running["agent"] == "running" {
		items = append(items, cloneHarness(ctx, d, p)...)
	}
	return items, st, p, nil
}

// cloneHarness runs hac harness-check in the agent container: harness files in the agent's
// clone whose content the human never committed on the host. A check that cannot run is drift.
func cloneHarness(ctx context.Context, d Deps, p sandboxPaths) []DriftItem {
	var out, errb bytes.Buffer
	err := d.Docker.Run(ctx, docker.IO{Stdout: &out, Stderr: &errb}, docker.Compose(p.project, p.compose,
		"exec", "-T", "--user", fmt.Sprintf("%d:%d", d.UID, d.GID), "agent", "/usr/local/lib/hac/hac", "harness-check")...)
	switch code := exitCodeOf(err); {
	case err == nil:
		return nil
	case code == 1:
		var items []DriftItem
		for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			if l != "" {
				items = append(items, DriftItem{"clone", requests.Sanitize(l), "harness file not made by the human"})
			}
		}
		return items
	default:
		return []DriftItem{{"clone", "harness-check", "could not run: " + requests.Sanitize(strings.TrimSpace(errb.String()+" "+err.Error()))}}
	}
}

func expectedServices(pr *prepared) []string {
	var out []string
	for _, c := range pr.components {
		out = append(out, "egress-"+c.Service)
		if c.Service == sandbox.ExecService {
			// profile only: it runs during hac exec --secrets
		} else if c.Service != "agent" {
			out = append(out, c.Service)
		} else {
			out = append(out, "agent")
		}
		if len(c.TCP()) > 0 {
			out = append(out, "tcp-"+c.Service)
		}
	}
	out = append(out, sortedKeys(pr.r.Effective.Services)...)
	return append(out, sandbox.SSHRelayService, sandbox.HarnessService)
}

// servicesState maps service → "running" or its state/health problem.
func servicesState(ctx context.Context, dk docker.Runner, p sandboxPaths) (map[string]string, error) {
	out, err := dk.Output(ctx, docker.Compose(p.project, p.compose, "ps", "--all", "--format", "json")...)
	if err != nil {
		return nil, err
	}
	type row struct{ Service, State, Health string }
	var rows []row
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return nil, err
		}
	} else {
		for _, l := range bytes.Split(trimmed, []byte("\n")) {
			var r row
			if len(bytes.TrimSpace(l)) == 0 {
				continue
			}
			if err := json.Unmarshal(l, &r); err != nil {
				return nil, err
			}
			rows = append(rows, r)
		}
	}
	res := map[string]string{}
	for _, r := range rows {
		switch {
		case r.State != "running":
			res[r.Service] = r.State
		case r.Health != "" && r.Health != "healthy":
			res[r.Service] = r.Health
		default:
			res[r.Service] = "running"
		}
	}
	return res, nil
}

func addSandboxCommands(root *cobra.Command, dir *string, d Deps, stdout, stderr io.Writer) {
	root.AddCommand(&cobra.Command{
		Use: "drift", Short: "Compare the running sandbox with the declaration, lock and last hac up",
		RunE: func(c *cobra.Command, _ []string) error {
			items, _, _, err := drift(c.Context(), *dir, d, stdout)
			if err != nil {
				return err
			}
			for _, i := range items {
				fmt.Fprintln(stdout, i)
			}
			if len(items) > 0 {
				return exitError{ExitViolations}
			}
			return nil
		},
	})

	execIn := func(ctx context.Context, p sandboxPaths, args ...string) error {
		tty := "-T"
		if d.TTY {
			tty = "-it"
		}
		full := docker.Compose(p.project, p.compose, append([]string{"exec", tty}, args...)...)
		err := d.Docker.Run(ctx, docker.IO{Stdin: d.Stdin, Stdout: stdout, Stderr: stderr}, full...)
		if code := exitCodeOf(err); code != 0 {
			return exitError{code}
		}
		return err
	}

	root.AddCommand(&cobra.Command{
		Use: "run <agent> [-- args...]", Short: "Start an agent inside the sandbox (terminal)",
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			r, _, _, err := resolve(*dir)
			if err != nil {
				return err
			}
			bin, ok := incontainer.AgentBins[args[0]]
			if _, declared := r.Effective.Agents[args[0]]; !ok || !declared {
				return fmt.Errorf("agent %q is not declared in harness.yaml", args[0])
			}
			items, _, p, err := drift(c.Context(), *dir, d, stdout)
			if err != nil {
				return err
			}
			if len(items) > 0 {
				for _, i := range items {
					fmt.Fprintln(stdout, i)
				}
				fmt.Fprintln(stdout, "the sandbox drifted from the harness: review the changes, then run hac up --accept-changes")
				if slices.ContainsFunc(items, func(i DriftItem) bool { return i.Kind == "clone" }) {
					fmt.Fprintln(stdout, "clone items: restore the files in the clone or file a change request; hac up --accept-changes does not accept them")
				}
				return exitError{ExitViolations}
			}
			remindPending(*dir, stderr)
			err = execIn(c.Context(), p, append([]string{"--user", "agent", "agent", bin}, args[1:]...)...)
			autoFetch(c.Context(), *dir, d, stdout, stderr)
			return err
		},
	})

	root.AddCommand(&cobra.Command{
		Use: "shell", Short: "Open a shell in the agent container",
		RunE: func(c *cobra.Command, _ []string) error {
			items, _, p, err := drift(c.Context(), *dir, d, stdout)
			if err != nil {
				return err
			}
			if len(items) > 0 {
				fmt.Fprintf(stderr, "warning: drift (%d item(s)); run hac drift\n", len(items))
			}
			return execIn(c.Context(), p, "--user", "agent", "agent", "bash", "-l")
		},
	})

	var execSecrets []string
	var execYes bool
	execCmd := &cobra.Command{
		Use: "exec [--secrets NAME,...] -- <command> [args...]", Short: "Run a project command inside the sandbox",
		Args: cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if len(execSecrets) > 0 {
				return execWithSecrets(c.Context(), *dir, d, execSecrets, execYes, args, stdout, stderr)
			}
			p, err := pathsFor(*dir, d)
			if err != nil {
				return err
			}
			return execIn(c.Context(), p, append([]string{"--user", "agent", "-w", render.Workspace, "agent"}, args...)...)
		},
	}
	execCmd.Flags().StringSliceVar(&execSecrets, "secrets", nil, "run in the one-shot exec container with these secrets from exec.secrets (real values from harness.local.yaml)")
	execCmd.Flags().BoolVar(&execYes, "yes", false, "with --secrets: run even if the agent's clone holds commits or changes you have not seen")
	root.AddCommand(execCmd)

	root.AddCommand(&cobra.Command{
		Use: "reset <service>", Short: "Drop a sandbox service's data and start it again", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			r, _, _, err := resolve(*dir)
			if err != nil {
				return err
			}
			p, err := pathsFor(*dir, d)
			if err != nil {
				return err
			}
			return resetService(c.Context(), d, p, r.Effective, args[0], stdout, stderr)
		},
	})

	var volumes, force bool
	down := &cobra.Command{
		Use: "down", Short: "Stop the sandbox (named volumes are kept unless --volumes)",
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := pathsFor(*dir, d)
			if err != nil {
				return err
			}
			running := agentRunning(c.Context(), d, p)
			if running {
				if r, _, _, err := resolve(*dir); err == nil {
					repairCredLinks(c.Context(), d, p, r.Effective)
				}
			}
			if volumes && !force {
				// the clone volume holds the agent's work: stop the agent so nothing changes under
				// the check, bring its branches home and refuse to destroy what a bundle cannot carry
				if running {
					if err := d.Docker.Run(c.Context(), docker.IO{Stdout: stderr, Stderr: stderr}, docker.Compose(p.project, p.compose, "stop", "agent")...); err != nil {
						return fmt.Errorf("stop the agent: %w", err)
					}
					running = false
				}
				if err := fetchAgentIn(c.Context(), *dir, d, false, stdout, stderr); err != nil {
					fmt.Fprintf(stdout, "hac down --volumes: could not fetch the agent's branches: %v\n", err)
					fmt.Fprintln(stdout, "the volumes hold the agent's clone; run hac down --volumes --force to remove them anyway")
					return exitError{1}
				}
				var vols []string
				if r, _, _, err := resolve(*dir); err == nil {
					vols = r.Effective.Volumes
				}
				why, err := unsavedWork(c.Context(), d, p, running, vols)
				if err != nil {
					return fmt.Errorf("check the agent's clone: %w", err)
				}
				if len(why) > 0 {
					fmt.Fprintln(stdout, "hac down --volumes would destroy work in the agent's clone:")
					for _, w := range why {
						fmt.Fprintln(stdout, "  "+w)
					}
					fmt.Fprintln(stdout, "commit it to a branch in the sandbox and run hac fetch, or run hac down --volumes --force")
					return exitError{1}
				}
			} else if running {
				autoFetch(c.Context(), *dir, d, stdout, stderr)
			}
			args := []string{"down"}
			if volumes {
				args = append(args, "--volumes")
			}
			if err := d.Docker.Run(c.Context(), docker.IO{Stdout: stderr, Stderr: stderr}, docker.Compose(p.project, p.compose, args...)...); err != nil {
				return fmt.Errorf("down: %w", err)
			}
			if volumes {
				// generated values belong to the service volumes just removed (dev services design §4.2)
				for _, sub := range []string{GeneratedDir, EnvDir} {
					if err := os.RemoveAll(filepath.Join(p.state, sub)); err != nil {
						return err
					}
				}
			}
			for _, f := range []string{sshEntryPath(d, p.project), filepath.Join(p.state, "state.json")} {
				if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			return nil
		},
	}
	down.Flags().BoolVar(&volumes, "volumes", false, "also remove the sandbox's named volumes, the agent's clone included")
	down.Flags().BoolVar(&force, "force", false, "with --volumes: skip the check for unsaved work in the agent's clone")
	root.AddCommand(down)
}
