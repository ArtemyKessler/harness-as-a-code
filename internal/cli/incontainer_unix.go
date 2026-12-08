//go:build unix

package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// addInContainerUnix registers the hidden in-container commands that need unix APIs.
func addInContainerUnix(root *cobra.Command, stdout, stderr io.Writer) {
	hook := &cobra.Command{Use: "hook", Hidden: true, Short: "Agent hooks run inside the sandbox"}
	hook.AddCommand(&cobra.Command{
		Use: "protect-paths", Short: "PreToolUse hook refusing edits of harness paths",
		RunE: func(*cobra.Command, []string) error {
			if code := incontainer.ProtectPaths(os.Stdin, stderr, incontainer.Poster(os.Getenv("HAC_AUDIT_URL"))); code != 0 {
				return exitError{code}
			}
			return nil
		},
	})
	hook.AddCommand(&cobra.Command{
		Use: "sync", Short: "SessionStart/UserPromptSubmit hook: sync the clone from the host remote (never blocks)",
		RunE: func(c *cobra.Command, _ []string) error {
			incontainer.SyncHook(c.Context(), render.Workspace, os.Stdin, stdout, stderr, incontainer.Poster(os.Getenv("HAC_AUDIT_URL")))
			return nil
		},
	})
	hook.AddCommand(&cobra.Command{
		Use: "audit", Short: "PreToolUse/SessionEnd hook journaling tool calls (never blocks)",
		RunE: func(*cobra.Command, []string) error {
			incontainer.AuditHook(os.Stdin, stderr, incontainer.Poster(os.Getenv("HAC_AUDIT_URL")))
			return nil
		},
	})
	root.AddCommand(hook)
	root.AddCommand(&cobra.Command{
		Use: "git-hook <name> [args...]", Hidden: true, Args: cobra.MinimumNArgs(1), DisableFlagParsing: true,
		Short: "Dispatch a git hook: the repository's hook, then Harness trailers on agent commits",
		RunE: func(_ *cobra.Command, args []string) error {
			if code := incontainer.GitHook(args[0], args[1:], os.Stdin, stdout, stderr); code != 0 {
				return exitError{code}
			}
			return nil
		},
	})
	root.AddCommand(&cobra.Command{
		Use: "agent-exec <agent> [args...]", Hidden: true, Args: cobra.MinimumNArgs(1),
		DisableFlagParsing: true,
		Short:              "Run an agent CLI under the one-agent lock",
		RunE: func(c *cobra.Command, args []string) error {
			// follow the host first, so a version the human just committed counts as accepted
			ctx, cancel := context.WithTimeout(c.Context(), incontainer.SyncTimeout)
			_, _ = incontainer.Sync(ctx, render.Workspace)
			cancel()
			bad, err := incontainer.CheckClone(c.Context(), render.Workspace, incontainer.HostRepoDir, incontainer.WorkspaceVolumes())
			if err != nil {
				return err
			}
			if err := incontainer.CheckCloneErr(bad); err != nil {
				return err
			}
			return incontainer.AgentExec("/run/hac/agent.lock", "/usr/local/lib/hac/real", args[0], args[1:],
				incontainer.Poster(os.Getenv("HAC_AUDIT_URL")))
		},
	})
	root.AddCommand(&cobra.Command{
		Use: "harness-check", Hidden: true, Args: cobra.NoArgs,
		Short: "List harness files in the agent clone that the human never accepted (for hac drift)",
		RunE: func(c *cobra.Command, _ []string) error {
			bad, err := incontainer.CheckClone(c.Context(), render.Workspace, incontainer.HostRepoDir, incontainer.WorkspaceVolumes())
			if err != nil {
				return err
			}
			for _, p := range bad {
				fmt.Fprintln(stdout, p)
			}
			if len(bad) > 0 {
				return exitError{1}
			}
			return nil
		},
	})
	root.AddCommand(&cobra.Command{
		Use: "secret-exec -- <command> [args...]", Hidden: true, Args: cobra.MinimumNArgs(1),
		Short: "Entrypoint of the exec container of hac exec --secrets: harness check, port forwards, then the command",
		RunE: func(c *cobra.Command, args []string) error {
			code := incontainer.SecretExec(c.Context(), render.Workspace, incontainer.HostRepoDir, incontainer.WorkspaceVolumes(),
				os.Getenv(incontainer.ForwardsEnv), args, stdout, stderr)
			if code != 0 {
				return exitError{code}
			}
			return nil
		},
	})
	var co incontainer.CloneOptions
	var seedFrom, seedTo []string
	ci := &cobra.Command{
		Use: "clone-init", Hidden: true, Args: cobra.NoArgs,
		Short: "Create the agent's clone in the workspace volume (once) from the read-only host repository",
		RunE: func(c *cobra.Command, _ []string) error {
			if len(seedFrom) != len(seedTo) {
				return fmt.Errorf("clone-init: --seed-from and --seed-to must pair up")
			}
			for i := range seedFrom {
				co.Seed = append(co.Seed, incontainer.SeedFile{From: seedFrom[i], To: seedTo[i]})
			}
			co.Stdout = stdout
			return incontainer.CloneInit(c.Context(), co)
		},
	}
	ci.Flags().StringVar(&co.Dir, "dir", render.Workspace, "workspace volume")
	ci.Flags().StringVar(&co.HostRepo, "host-repo", incontainer.HostRepoDir, "read-only host git dir")
	ci.Flags().StringVar(&co.Branch, "branch", "", "host branch (empty: detached)")
	ci.Flags().StringVar(&co.Commit, "commit", "", "host HEAD commit")
	ci.Flags().StringVar(&co.SeedDir, "seed-dir", "", "staged seed sources")
	ci.Flags().StringArrayVar(&seedFrom, "seed-from", nil, "seed source (pairs with --seed-to)")
	ci.Flags().StringArrayVar(&seedTo, "seed-to", nil, "seed target in the clone")
	ci.MarkFlagRequired("commit")
	root.AddCommand(ci)
	root.AddCommand(&cobra.Command{
		Use: "sandbox-init", Hidden: true, Short: "Agent container init: CA trust, agent lock, sshd",
		RunE: func(*cobra.Command, []string) error { return incontainer.SandboxInit(stdout, stderr) },
	})
}

// addAuthInContainer adds the hidden sign-in helpers run inside the agent container.
func addAuthInContainer(group *cobra.Command, stdout io.Writer) {
	group.AddCommand(&cobra.Command{
		Use: "key <agent>", Hidden: true, Args: cobra.ExactArgs(1),
		Short: "Print the agent's API key (Claude Code apiKeyHelper)",
		RunE: func(_ *cobra.Command, args []string) error {
			return incontainer.AuthKey(args[0], incontainer.DefaultAuthPaths.Run, stdout)
		},
	})
	group.AddCommand(&cobra.Command{
		Use: "repair <agent>", Hidden: true, Args: cobra.ExactArgs(1),
		Short: "Point the agent's credentials file at its login volume again",
		RunE: func(_ *cobra.Command, args []string) error {
			return incontainer.RepairCredLink(incontainer.DefaultAuthPaths.CredFile(args[0]))
		},
	})
}
