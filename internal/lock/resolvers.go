package lock

import (
	"fmt"
	"strings"

	"github.com/Masterminds/semver/v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Resolvers reach the network or git. Generate depends only on this interface.
type Resolvers struct {
	Versions func(pkg string) ([]string, error)                       // all published versions of a package
	Digest   func(ref string) (string, error)                         // "sha256:<hex>" for repo:tag
	Git      func(url, ref string) (commit, sha256 string, err error) // content hash from git objects
	Image    func(ref string) (ImageInfo, error)                      // platforms and labels of repo:tag; ErrImageNotFound
	// Package resolves a package MCP to an exact version and its lockfiles (LockFiles, by base name).
	Package func(p spec.Package) (version string, files map[string][]byte, err error)
}

// AgentPackages maps agent keys to their npm packages.
var AgentPackages = map[string]string{
	"claude-code": "@anthropic-ai/claude-code",
	"codex":       "@openai/codex",
}

// PickVersion keeps current when it still satisfies rng and upgrade is false; otherwise it picks
// the highest stable version in versions that satisfies rng.
func PickVersion(rng string, versions []string, current string, upgrade bool) (string, error) {
	c, err := semver.NewConstraint(rng)
	if err != nil {
		return "", fmt.Errorf("version range %q: %w", rng, err)
	}
	if !upgrade && current != "" {
		if v, err := semver.NewVersion(current); err == nil && c.Check(v) {
			return current, nil
		}
	}
	var best *semver.Version
	for _, s := range versions {
		v, err := semver.NewVersion(s)
		if err != nil || v.Prerelease() != "" || !c.Check(v) {
			continue
		}
		if best == nil || v.GreaterThan(best) {
			best = v
		}
	}
	if best == nil {
		return "", fmt.Errorf("no version satisfies %s", rng)
	}
	return best.Original(), nil
}

// SplitGitRef splits "git+https://host/repo@ref" into URL and ref. Only https is allowed.
func SplitGitRef(entry string) (url, ref string, err error) {
	rest, ok := strings.CutPrefix(entry, "git+")
	if !ok || !strings.HasPrefix(rest, "https://") {
		return "", "", fmt.Errorf("%s: only https git sources are supported", entry)
	}
	i := strings.LastIndex(rest, "@")
	if i <= len("https://") {
		return "", "", fmt.Errorf("%s: missing @<ref>", entry)
	}
	return rest[:i], rest[i+1:], nil
}
