package cli

import (
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/harnessmcp"
	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/mcpbridge"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
)

// addInContainer registers the hidden commands that run inside sandbox containers.
func addInContainer(root *cobra.Command, stdout, stderr io.Writer) {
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

	addHarnessService(root, stdout, stderr)
}

// auditResource describes the sandbox for journal records (set by compose).
func auditResource() audit.Resource {
	return audit.Resource{Project: os.Getenv("HAC_PROJECT"), LockHash: os.Getenv("HAC_LOCK_HASH"), LocalHash: os.Getenv("HAC_LOCAL_HASH")}
}

// addHarnessService registers the commands of the built-in mcp-harness service.
func addHarnessService(root *cobra.Command, stdout, stderr io.Writer) {
	var reqDir, logDir, wsDir, listen string
	dirs := func(c *cobra.Command) {
		c.Flags().StringVar(&reqDir, "requests", "/requests", "change request directory (rw)")
		c.Flags().StringVar(&logDir, "logs", "/logs", "journal directory (rw)")
		c.Flags().StringVar(&wsDir, "workspace", "/workspace", "repository (ro)")
	}
	check := func() error {
		if reqDir == "" || logDir == "" || wsDir == "" {
			return fmt.Errorf("--requests, --logs and --workspace must be set")
		}
		return nil
	}
	mcp := &cobra.Command{
		Use: "harness-mcp", Hidden: true, Short: "stdio MCP server for harness change requests",
		RunE: func(*cobra.Command, []string) error {
			if err := check(); err != nil {
				return err
			}
			ws, err := os.OpenRoot(wsDir)
			if err != nil {
				return err
			}
			w := &audit.Writer{Dir: logDir, Res: auditResource()}
			s := &harnessmcp.Server{Store: requests.Store{Dir: reqDir}, Workspace: ws.FS(),
				Audit: func(e audit.Event) {
					if err := w.Write(e); err != nil {
						fmt.Fprintln(stderr, "hac: audit:", err)
					}
				}}
			return s.Serve(os.Stdin, stdout)
		},
	}
	dirs(mcp)
	root.AddCommand(mcp)
	srv := &cobra.Command{
		Use: "harness-server", Hidden: true, Short: "Serve the harness MCP (/mcp) and the audit journal (/audit)",
		RunE: func(*cobra.Command, []string) error {
			if err := check(); err != nil {
				return err
			}
			self, err := os.Executable()
			if err != nil {
				return err
			}
			w := &audit.Writer{Dir: logDir, Res: auditResource()}
			cmd := []string{self, "harness-mcp", "--requests", reqDir, "--logs", logDir, "--workspace", wsDir}
			fmt.Fprintf(stderr, "hac harness-server: serving /mcp and /audit on %s\n", listen)
			return http.ListenAndServe(listen, harnessmcp.HTTPHandler(cmd, w))
		},
	}
	dirs(srv)
	srv.Flags().StringVar(&listen, "listen", ":8080", "listen address")
	root.AddCommand(srv)
}
