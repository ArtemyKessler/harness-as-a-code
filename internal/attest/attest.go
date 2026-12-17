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

// ErrUnavailable means gh could not reach the attestations API: not logged in, no token, or
// no network. It is not a verification failure.
var ErrUnavailable = errors.New("attestations API unavailable")

// Workflow is the generated workflow that builds and attests the base image.
const Workflow = ".github/workflows/hac.yml"

var unavailableHints = []string{"gh auth login", "GH_TOKEN", "HTTP 401", "error connecting to", "dial tcp", "no such host"}

// RepoFromRemote returns owner/repo of a github.com remote URL, or "".
func RepoFromRemote(url string) string {
	rest := ""
	for _, p := range []string{"https://github.com/", "ssh://git@github.com/", "git@github.com:"} {
		if r, ok := strings.CutPrefix(url, p); ok {
			rest = r
		}
	}
	rest = strings.TrimSuffix(strings.TrimSuffix(rest, "/"), ".git")
	if o, r, ok := strings.Cut(rest, "/"); !ok || o == "" || r == "" || strings.Contains(r, "/") {
		return ""
	}
	return rest
}

// Verify runs gh attestation verify for ref (image@digest): the attestation must be signed by
// repo's (owner/repo) hac.yml workflow.
func Verify(ctx context.Context, ref, repo string) error {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return ErrNoGH
	}
	cmd := exec.CommandContext(ctx, gh, "attestation", "verify", "oci://"+ref, "--repo", repo,
		"--signer-workflow", repo+"/"+Workflow)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		for _, h := range unavailableHints {
			if strings.Contains(msg, h) {
				return fmt.Errorf("attestation of %s: %w: %s", ref, ErrUnavailable, msg)
			}
		}
		return fmt.Errorf("attestation of %s: %v: %s", ref, err, msg)
	}
	return nil
}
