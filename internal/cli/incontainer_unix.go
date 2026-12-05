//go:build unix

package cli

import (
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
)

// addInContainerUnix registers the hidden in-container commands that need unix APIs.
func addInContainerUnix(root *cobra.Command, stdout, stderr io.Writer) {
	hook := &cobra.Command{Use: "hook", Hidden: true, Short: "Agent hooks run inside the sandbox"}
	hook.AddCommand(&cobra.Command{
		Use: "protect-paths", Short: "PreToolUse hook refusing edits of harness paths",
		RunE: func(*cobra.Command, []string) error {
			if code := incontainer.ProtectPaths(os.Stdin, stderr); code != 0 {
				return exitError{code}
			}
			return nil
		},
	})
	root.AddCommand(hook)
	root.AddCommand(&cobra.Command{
		Use: "agent-exec <agent> [args...]", Hidden: true, Args: cobra.MinimumNArgs(1),
		DisableFlagParsing: true,
		Short:              "Run an agent CLI under the one-agent lock",
		RunE: func(_ *cobra.Command, args []string) error {
			return incontainer.AgentExec("/run/hac/agent.lock", "/usr/local/lib/hac/real", args[0], args[1:])
		},
	})
	root.AddCommand(&cobra.Command{
		Use: "sandbox-init", Hidden: true, Short: "Agent container init: CA trust, agent lock, sshd",
		RunE: func(*cobra.Command, []string) error { return incontainer.SandboxInit(stdout, stderr) },
	})
}
