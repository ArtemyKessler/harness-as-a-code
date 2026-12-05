package harnessmcp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
)

func TestHarnessServerRoutes(t *testing.T) {
	logs := t.TempDir()
	w := &audit.Writer{Dir: logs}
	t.Setenv("HAC_FAKE_HARNESS_MCP", t.TempDir())
	s := httptest.NewServer(HTTPHandler([]string{os.Args[0], "-test.run=^$"}, w))
	defer s.Close()

	if r, err := http.Get(s.URL + "/healthz"); err != nil || r.StatusCode != 200 {
		t.Fatalf("healthz: %v %v", err, r)
	}
	r, err := http.Post(s.URL+"/audit", "application/json", strings.NewReader(`{"event":"tool.call","body":"Bash"}`))
	if err != nil || r.StatusCode != 204 {
		t.Fatalf("audit: %v %v", err, r)
	}
	if m, _ := filepath.Glob(filepath.Join(logs, "*.jsonl")); len(m) != 1 {
		t.Fatalf("journal: %v", m)
	}
	req, _ := http.NewRequest("POST", s.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Mcp-Session-Id") == "" {
		t.Fatalf("mcp: %v %v", err, resp)
	}
}
