package attest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyArgs(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "args")
	os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho \"$@\" > "+log+"\n[ \"$FAIL\" = 1 ] && { echo boom >&2; exit 1; }\nexit 0\n"), 0o755)
	t.Setenv("PATH", bin)
	if err := Verify(context.Background(), "ghcr.io/acme/app/hac-base@sha256:00", "acme/app"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	if strings.TrimSpace(string(b)) != "attestation verify oci://ghcr.io/acme/app/hac-base@sha256:00 --repo acme/app --signer-workflow acme/app/.github/workflows/hac.yml" {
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

func TestVerifyUnavailable(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho \"$MSG\" >&2; exit 1\n"), 0o755)
	t.Setenv("PATH", bin)
	for msg, unavailable := range map[string]bool{
		"gh: To use GitHub CLI in a GitHub Actions workflow, set the GH_TOKEN environment variable.": true,
		"To get started with GitHub CLI, please run:  gh auth login":                                 true,
		"HTTP 401: Bad credentials":                    true,
		"error connecting to api.github.com":           true,
		"✗ Verification failed: no attestations found": false,
	} {
		t.Setenv("MSG", msg)
		err := Verify(context.Background(), "x", "acme/app")
		if err == nil || errors.Is(err, ErrUnavailable) != unavailable {
			t.Errorf("%q: %v", msg, err)
		}
	}
}

func TestRepoFromRemote(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/Acme/app.git": "Acme/app", "git@github.com:acme/app.git": "acme/app",
		"ssh://git@github.com/acme/app": "acme/app", "https://gitlab.com/acme/app.git": "", "": "",
	} {
		if got := RepoFromRemote(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}
