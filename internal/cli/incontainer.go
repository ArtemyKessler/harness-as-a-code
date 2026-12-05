package cli

import (
	"fmt"
	"io"
	"net/http"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/mcpbridge"
)

// addInContainer registers the hidden commands that run inside sandbox containers.
func addInContainer(root *cobra.Command, stderr io.Writer) {
	var listen, secretsDir string
	bridge := &cobra.Command{
		Use: "mcp-bridge -- <command> [args...]", Hidden: true,
		Short: "Serve a stdio MCP server over streamable HTTP",
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return fmt.Errorf("mcp-bridge: missing MCP server command")
			}
			env, err := mcpbridge.SecretsEnv(secretsDir)
			if err != nil {
				return err
			}
			fmt.Fprintf(stderr, "hac mcp-bridge: serving %s on %s/mcp\n", args[0], listen)
			return http.ListenAndServe(listen, mcpbridge.New(mcpbridge.Config{Command: args, Env: env}))
		},
	}
	bridge.Flags().StringVar(&listen, "listen", ":8080", "listen address")
	bridge.Flags().StringVar(&secretsDir, "secrets-dir", "/run/hac/secrets", "directory of secret files passed as env")
	root.AddCommand(bridge)

	root.AddCommand(&cobra.Command{
		Use: "probe <http://...|tcp://host:port>", Hidden: true, Args: cobra.ExactArgs(1),
		Short: "Health check used by sandbox containers",
		RunE: func(_ *cobra.Command, args []string) error {
			if err := incontainer.Probe(args[0]); err != nil {
				fmt.Fprintln(stderr, "hac probe:", err)
				return exitError{ExitViolations}
			}
			return nil
		},
	})
}
