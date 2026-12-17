// Package attest verifies GitHub artifact attestations of the base image through the gh CLI
// (CI design §5.4). gh is optional on developer machines: ErrNoGH lets callers warn instead.
package attest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// ErrNoGH means the gh CLI is not on PATH.
var ErrNoGH = errors.New("gh not found")

// OwnerOf returns the owner of a ghcr.io image reference.
func OwnerOf(image string) (string, bool) {
	rest, ok := strings.CutPrefix(image, "ghcr.io/")
	if !ok {
		return "", false
	}
	owner, _, _ := strings.Cut(rest, "/")
	return owner, owner != ""
}

// Verify runs gh attestation verify for ref (image@digest), signed by a workflow of owner.
func Verify(ctx context.Context, ref, owner string) error {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return ErrNoGH
	}
	cmd := exec.CommandContext(ctx, gh, "attestation", "verify", "oci://"+ref, "--owner", owner)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("attestation of %s: %v: %s", ref, err, strings.TrimSpace(errb.String()))
	}
	return nil
}
