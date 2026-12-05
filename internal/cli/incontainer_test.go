package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"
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
