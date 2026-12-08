//go:build unix

package incontainer

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestSecretExecRefusesUnacceptedHarness(t *testing.T) {
	host, clone := checkRig(t)
	os.WriteFile(filepath.Join(clone, "CLAUDE.md"), []byte("agent\n"), 0o644)
	marker := filepath.Join(t.TempDir(), "ran")
	code := SecretExec(context.Background(), clone, filepath.Join(host, ".git"), nil, "", []string{"touch", marker}, io.Discard, io.Discard)
	if code != 3 {
		t.Fatalf("code %d", code)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("command ran")
	}
}

func TestSecretExecRunsAndPassesExitCode(t *testing.T) {
	host, clone := checkRig(t)
	if code := SecretExec(context.Background(), clone, filepath.Join(host, ".git"), nil, "", []string{"sh", "-c", "exit 7"}, io.Discard, io.Discard); code != 7 {
		t.Fatalf("code %d", code)
	}
}
