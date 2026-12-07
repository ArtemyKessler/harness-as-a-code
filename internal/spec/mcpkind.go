package spec

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
)

// Remote MCP sign-in modes (auth).
const (
	AuthNone   = "none"
	AuthHeader = "header"
	AuthOAuth  = "oauth"
)

// Kind is "image", "command", "package" or "url"; "" when not exactly one is set.
func (m MCP) Kind() string {
	kind, n := "", 0
	for _, k := range []struct{ name, v string }{{"image", m.Image}, {"command", m.Command}, {"package", m.Package}, {"url", m.URL}} {
		if k.v != "" {
			kind, n = k.name, n+1
		}
	}
	if n != 1 {
		return ""
	}
	return kind
}

// AuthMode is Auth with the default applied.
func (m MCP) AuthMode() string {
	if m.Auth == "" {
		return AuthNone
	}
	return m.Auth
}

// Package is a parsed package reference.
type Package struct {
	Eco  string // "npm" | "pypi"
	Name string
	Spec string // npm: semver range; pypi: PEP 440 specifier; "" = any
}

var (
	npmName  = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*$`)
	pypiName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)
	pypiSpec = regexp.MustCompile(`^(\[[A-Za-z0-9,._-]+\])?((===?|~=|!=|<=|>=|<|>)[A-Za-z0-9.*+!_-]+)(\s*,\s*(===?|~=|!=|<=|>=|<|>)[A-Za-z0-9.*+!_-]+)*$`)
)

// ParsePackage parses "npm:<name>[@<range>]" or "pypi:<name>[<specifier>]".
func ParsePackage(s string) (Package, error) {
	eco, rest, ok := strings.Cut(s, ":")
	switch {
	case !ok || rest == "":
		return Package{}, fmt.Errorf("package %q: want npm:<name>@<range> or pypi:<name><specifier>", s)
	case eco == "npm":
		name, rng := rest, ""
		if i := strings.LastIndex(rest, "@"); i > 0 {
			name, rng = rest[:i], rest[i+1:]
			if rng == "" {
				return Package{}, fmt.Errorf("package %q: empty version range", s)
			}
			if _, err := semver.NewConstraint(rng); err != nil {
				return Package{}, fmt.Errorf("package %q: version range: %w", s, err)
			}
		}
		if !npmName.MatchString(name) {
			return Package{}, fmt.Errorf("package %q: invalid npm package name", s)
		}
		return Package{Eco: "npm", Name: name, Spec: rng}, nil
	case eco == "pypi":
		i := strings.IndexAny(rest, "[=<>!~")
		name, spec := rest, ""
		if i >= 0 {
			name, spec = rest[:i], strings.TrimSpace(rest[i:])
		}
		if !pypiName.MatchString(name) {
			return Package{}, fmt.Errorf("package %q: invalid PyPI package name", s)
		}
		if spec != "" && !pypiSpec.MatchString(spec) {
			return Package{}, fmt.Errorf("package %q: invalid version specifier", s)
		}
		return Package{Eco: "pypi", Name: name, Spec: spec}, nil
	}
	return Package{}, fmt.Errorf("package %q: ecosystem must be npm or pypi", s)
}

var exactSemver = regexp.MustCompile(`^v?\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

// Exact reports whether Spec pins one version.
func (p Package) Exact() bool {
	switch p.Eco {
	case "npm":
		return exactSemver.MatchString(p.Spec)
	case "pypi":
		v, ok := strings.CutPrefix(p.Spec, "==")
		return ok && v != "" && !strings.ContainsAny(v, "*,<>!=~ ")
	}
	return false
}

// String renders the declaration form.
func (p Package) String() string {
	if p.Eco == "npm" && p.Spec != "" {
		return "npm:" + p.Name + "@" + p.Spec
	}
	return p.Eco + ":" + p.Name + p.Spec
}
