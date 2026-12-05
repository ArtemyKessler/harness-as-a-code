// Package cli implements the hac command line.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/plan"
	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/claudecode"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/codex"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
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

// Run executes hac with args and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	var dir string
	root := &cobra.Command{Use: "hac", Short: "Harness as Code for agentic development", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().StringVarP(&dir, "chdir", "C", ".", "repository root")
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetArgs(args)

	root.AddCommand(&cobra.Command{
		Use: "validate", Short: "Check the declaration and policies",
		RunE: func(*cobra.Command, []string) error {
			_, _, vs, err := resolve(dir)
			if err != nil {
				return err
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
			files, snap, err := build(r, fsys)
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
			_, snap, err := build(r, fsys)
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

	root.AddCommand(&cobra.Command{
		Use: "init", Short: "Create a starter harness in this repository",
		RunE: func(*cobra.Command, []string) error { return initRepo(dir, stdout) },
	})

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
	team, err := spec.Load(fsys, "harness.yaml")
	if err != nil {
		return nil, nil, nil, err
	}
	var local *spec.LoadResult
	if _, err := fs.Stat(fsys, "harness.local.yaml"); err == nil {
		if local, err = spec.Load(fsys, "harness.local.yaml"); err != nil {
			return nil, nil, nil, err
		}
	}
	r, vs := spec.Merge(team, local)
	vs = append(vs, policy.Check(r, fsys)...)
	return r, fsys, vs, nil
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

func build(r *spec.Resolved, fsys fs.FS) (map[string]render.FileSet, plan.Snapshot, error) {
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
	return files, plan.Build(r, files, warns, fsys), nil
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
	guard := []map[string]any{{"hooks": []map[string]string{{"type": "command", "command": guardCommand}}}}
	hooksDoc := render.JSON(map[string]any{"hooks": map[string]any{"SessionStart": guard}})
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
	for _, line := range []string{"harness.local.yaml", ".hac/"} {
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
