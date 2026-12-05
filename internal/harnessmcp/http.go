package harnessmcp

import (
	"net/http"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/mcpbridge"
)

// HTTPHandler serves /mcp (the stdio server command over mcpbridge), /audit and /healthz.
func HTTPHandler(mcpCommand []string, w *audit.Writer) http.Handler {
	mux := http.NewServeMux()
	bridge := mcpbridge.New(mcpbridge.Config{Command: mcpCommand})
	mux.Handle("/mcp", bridge)
	mux.Handle("/healthz", bridge)
	mux.Handle("/audit", audit.Handler(w, audit.SandboxEvents))
	return mux
}
