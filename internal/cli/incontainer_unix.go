//go:build unix

package cli

import (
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
		RunE: func(_ *cobra.Command, args []string) error {
			if err := incontainer.CheckHarness(os.DirFS(render.Workspace), incontainer.BaselineFile, incontainer.WorkspaceVolumes()); err != nil {
				return err
			}
			return incontainer.AgentExec("/run/hac/agent.lock", "/usr/local/lib/hac/real", args[0], args[1:],
				incontainer.Poster(os.Getenv("HAC_AUDIT_URL")))
		},
	})
	root.AddCommand(&cobra.Command{
		Use: "sandbox-init", Hidden: true, Short: "Agent container init: CA trust, agent lock, sshd",
		RunE: func(*cobra.Command, []string) error { return incontainer.SandboxInit(stdout, stderr) },
	})
}
