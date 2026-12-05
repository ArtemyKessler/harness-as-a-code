package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/version"
)

func TestProbeCommand(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer s.Close()
	if code, _, errOut := run("probe", s.URL); code != 0 {
		t.Fatal(code, errOut)
	}
	if code, _, _ := run("probe", "tcp://127.0.0.1:1"); code != 1 {
		t.Fatalf("closed port: code %d", code)
	}
}

func TestMCPBridgeNeedsCommand(t *testing.T) {
	if code, _, _ := run("mcp-bridge"); code != ExitUsage {
		t.Fatalf("code %d", code)
	}
}

func TestHookProtectPathsCommand(t *testing.T) {
	r, w, _ := os.Pipe()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	w.WriteString(`{"tool_name":"Write","tool_input":{"file_path":"/workspace/harness.yaml"}}`)
	w.Close()
	code, _, errOut := run("hook", "protect-paths")
	if code != 2 || !strings.Contains(errOut, "harness.yaml is part of the harness") {
		t.Fatalf("code %d: %s", code, errOut)
	}
}

func TestRuntimeImageDefault(t *testing.T) {
	if version.RuntimeImage != "hac-runtime:dev" {
		t.Fatal(version.RuntimeImage)
	}
}

func TestInitGitignoreDevcontainer(t *testing.T) {
	dir := t.TempDir()
	if code, _, e := run("-C", dir, "init"); code != 0 {
		t.Fatal(e)
	}
	gi, _ := os.ReadFile(dir + "/.gitignore")
	if !strings.Contains(string(gi), ".devcontainer/hac/\n") {
		t.Fatalf(".gitignore = %q", gi)
	}
}

func TestHarnessMCPCommand(t *testing.T) {
	req, ws := t.TempDir(), t.TempDir()
	os.WriteFile(ws+"/harness.yaml", []byte("version: 1\n"), 0o644)
	r, w, _ := os.Pipe()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	w.WriteString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")
	w.Close()
	code, out, errOut := run("harness-mcp", "--requests", req, "--logs", t.TempDir(), "--workspace", ws)
	if code != 0 || !strings.Contains(out, "request_change") {
		t.Fatalf("code %d: %s %s", code, out, errOut)
	}
}

func TestHarnessServerNeedsDirs(t *testing.T) {
	if code, _, errOut := run("harness-server", "--requests", "", "--logs", "/x"); code != ExitUsage {
		t.Fatalf("code %d: %s", code, errOut)
	}
}
