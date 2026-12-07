package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// addMCPCommands registers hac mcp login (import design §4.2).
func addMCPCommands(root *cobra.Command, dir *string, d Deps, stdout, stderr io.Writer) {
	group := &cobra.Command{Use: "mcp", Short: "Remote MCP servers"}
	group.AddCommand(&cobra.Command{
		Use:   "login <agent> <server>",
		Short: "Sign an agent in to a remote OAuth MCP server inside the sandbox",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			agent, name := args[0], args[1]
			r, _, _, err := resolve(*dir)
			if err != nil {
				return err
			}
			e := r.Effective
			if _, ok := e.Agents[agent]; !ok {
				return fmt.Errorf("agent %q is not declared in harness.yaml", agent)
			}
			if m, ok := e.MCP[name]; !ok || m.Kind() != "url" || m.AuthMode() != spec.AuthOAuth {
				return fail(stderr, "%s is not a remote OAuth MCP server (auth: oauth)", name)
			}
			p, err := pathsFor(*dir, d)
			if err != nil {
				return err
			}
			if !agentRunning(c.Context(), d, p) {
				return fail(stderr, "the sandbox is not running: run hac up first")
			}
			fmt.Fprintln(stdout, "open the printed link in your browser, then paste the address you were redirected to")
			tty := "-T"
			if d.TTY {
				tty = "-it"
			}
			cmd := []string{"exec", tty, "--user", "agent", "agent", realBin(agent), "mcp", "login", name, "--no-browser"}
			lerr := d.Docker.Run(c.Context(), docker.IO{Stdin: d.Stdin, Stdout: stdout, Stderr: stderr}, docker.Compose(p.project, p.compose, cmd...)...)
			rerr := d.Docker.Run(c.Context(), docker.IO{Stdout: stderr, Stderr: stderr},
				docker.Compose(p.project, p.compose, "exec", "-T", "--user", "agent", "agent", "/usr/local/lib/hac/hac", "auth", "repair", agent)...)
			if err := hostEvent(*dir, d, audit.MCPLogin, "remote MCP sign-in", map[string]any{
				"hac.agent": agent, "hac.mcp": name, "hac.ok": lerr == nil && rerr == nil}); err != nil {
				fmt.Fprintln(stderr, "hac: audit unavailable:", err)
			}
			if lerr != nil {
				if code := exitCodeOf(lerr); code != 0 {
					return exitError{code}
				}
				return lerr
			}
			return rerr
		},
	})
	root.AddCommand(group)
}

// oauthStatusLines tell how to sign in to each remote OAuth server.
func oauthStatusLines(e spec.Harness) []string {
	var out []string
	for _, n := range sandbox.OAuthMCPs(e) {
		out = append(out, fmt.Sprintf("remote MCP %s (oauth): sign in with hac mcp login <agent> %s", n, n))
	}
	return out
}
