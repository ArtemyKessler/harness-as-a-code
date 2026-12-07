package cli

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/harnessmcp"
	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/mcpbridge"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
)

// addInContainer registers the hidden commands that run inside sandbox containers.
func addInContainer(root *cobra.Command, stdout, stderr io.Writer) {
	var listen, secretsDir, upstream string
	var headerFlags []string
	bridge := &cobra.Command{
		Use: "mcp-bridge [--upstream <url> --header Name=value]... | -- <command> [args...]", Hidden: true,
		Short: "Serve a stdio MCP server, or relay a remote one, over streamable HTTP",
		RunE: func(_ *cobra.Command, args []string) error {
			if (len(args) == 0) == (upstream == "") {
				return fmt.Errorf("mcp-bridge: give either --upstream or a server command")
			}
			env, err := mcpbridge.SecretsEnv(secretsDir)
			if err != nil {
				return err
			}
			if upstream != "" {
				headers, err := relayHeaders(headerFlags)
				if err != nil {
					return err
				}
				secrets := map[string]string{}
				for _, kv := range env {
					k, v, _ := strings.Cut(kv, "=")
					secrets[k] = v
				}
				h, err := mcpbridge.NewRelay(mcpbridge.RelayConfig{Upstream: upstream, Headers: headers, Secrets: secrets})
				if err != nil {
					return err
				}
				fmt.Fprintf(stderr, "hac mcp-bridge: relaying %s on %s/mcp\n", upstream, listen)
				return http.ListenAndServe(listen, h)
			}
			fmt.Fprintf(stderr, "hac mcp-bridge: serving %s on %s/mcp\n", args[0], listen)
			return http.ListenAndServe(listen, mcpbridge.New(mcpbridge.Config{Command: args, Env: env}))
		},
	}
	bridge.Flags().StringVar(&listen, "listen", ":8080", "listen address")
	bridge.Flags().StringVar(&secretsDir, "secrets-dir", "/run/hac/secrets", "directory of secret files passed as env")
	bridge.Flags().StringVar(&upstream, "upstream", "", "relay this remote MCP URL instead of running a command")
	bridge.Flags().StringArrayVar(&headerFlags, "header", nil, "Name=value header added by the relay; ${NAME} expands a secret")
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

var headerName = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// relayHeaders parses repeated --header Name=value flags.
func relayHeaders(flags []string) (map[string]string, error) {
	out := map[string]string{}
	for _, f := range flags {
		k, v, ok := strings.Cut(f, "=")
		if !ok || !headerName.MatchString(k) {
			return nil, fmt.Errorf("--header %q: want Name=value", f)
		}
		out[k] = v
	}
	return out, nil
}
