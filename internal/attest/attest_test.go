package attest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnerOf(t *testing.T) {
	for in, want := range map[string]string{"ghcr.io/acme/app/hac-base": "acme", "ghcr.io/Acme/x@sha256:00": "Acme", "docker.io/acme/x": "", "ghcr.io/": ""} {
		if got, ok := OwnerOf(in); got != want || ok != (want != "") {
			t.Errorf("%s: %q %v", in, got, ok)
		}
	}
}

func TestVerifyArgs(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "args")
	os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho \"$@\" > "+log+"\n[ \"$FAIL\" = 1 ] && { echo boom >&2; exit 1; }\nexit 0\n"), 0o755)
	t.Setenv("PATH", bin)
	if err := Verify(context.Background(), "ghcr.io/acme/app/hac-base@sha256:00", "acme"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	if strings.TrimSpace(string(b)) != "attestation verify oci://ghcr.io/acme/app/hac-base@sha256:00 --owner acme" {
		t.Fatalf("args %q", b)
	}
	t.Setenv("FAIL", "1")
	if err := Verify(context.Background(), "x", "acme"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := Verify(context.Background(), "x", "acme"); !errors.Is(err, ErrNoGH) {
		t.Fatalf("no gh: %v", err)
	}
}
