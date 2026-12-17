// Package lock reads, writes, generates and verifies harness.lock (spec §5.4).
package lock

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/Masterminds/semver/v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

const FileName = "harness.lock"

type Lock struct {
	LockVersion int                   `json:"lockVersion"`
	Hac         string                `json:"hac"`
	Agents      map[string]AgentPin   `json:"agents"`
	Images      map[string]ImagePin   `json:"images"`             // "mcp:<name>", "runtime"
	Skills      map[string]SkillPin   `json:"skills"`             // git+… entry from the declaration
	Files       map[string]string     `json:"files"`              // repo path → "sha256:<hex>"
	Packages    map[string]PackagePin `json:"packages,omitempty"` // "mcp:<name>"
}

// PackagePin is the exact version of a package MCP; its dependency tree is in LockDir.
type PackagePin struct {
	Package string `json:"package"` // the declared reference
	Version string `json:"version"`
}

// LockDir holds the dependency lockfiles of package MCP name.
func LockDir(name string) string { return "harness/locks/mcp-" + name }

// LockFiles are the files LockDir holds for an ecosystem.
func LockFiles(eco string) []string {
	if eco == "pypi" {
		return []string{"requirements.txt"}
	}
	return []string{"package-lock.json", "package.json"}
}

type AgentPin struct {
	Range   string `json:"range"`
	Package string `json:"package"`
	Version string `json:"version"`
}

// ImagePin pins an image. For "runtime", Ref is the Dockerfile, Image the registry repository and
// Context the build-context hash (CI design §5.2); its Digest stays empty until CI builds it.
// Dockerfile is the hash of hac 0.1 runtime pins, kept only so old locks parse.
type ImagePin struct {
	Ref        string `json:"ref"`
	Image      string `json:"image,omitempty"`
	Context    string `json:"context,omitempty"`
	Digest     string `json:"digest"`
	Dockerfile string `json:"dockerfile,omitempty"`
}

type SkillPin struct {
	Commit string `json:"commit"`
	SHA256 string `json:"sha256"`
}

var (
	digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Parse strictly decodes a lock file.
func Parse(b []byte) (*Lock, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var l Lock
	if err := dec.Decode(&l); err != nil {
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	if l.LockVersion != 1 {
		return nil, fmt.Errorf("%s: unsupported lockVersion %d", FileName, l.LockVersion)
	}
	return &l, nil
}

// Marshal encodes l deterministically (encoding/json sorts map keys) with a trailing newline.
func (l *Lock) Marshal() []byte {
	c := *l
	if c.Agents == nil {
		c.Agents = map[string]AgentPin{}
	}
	if c.Images == nil {
		c.Images = map[string]ImagePin{}
	}
	if c.Skills == nil {
		c.Skills = map[string]SkillPin{}
	}
	if c.Files == nil {
		c.Files = map[string]string{}
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		panic(err)
	}
	return append(b, '\n')
}

// Check validates the format of pinned values (spec §7.4: only exact digests and commits).
func (l *Lock) Check() []spec.Violation {
	var vs []spec.Violation
	bad := func(path, msg string) {
		vs = append(vs, spec.Violation{Rule: "lock.invalid", Path: path, Msg: msg})
	}
	if l.Hac != "dev" {
		if _, err := semver.NewVersion(l.Hac); err != nil {
			bad("hac", fmt.Sprintf("%q is not a hac version", l.Hac))
		}
	}
	for _, k := range keys(l.Agents) {
		if _, err := semver.StrictNewVersion(trimV(l.Agents[k].Version)); err != nil {
			bad("agents."+k+".version", fmt.Sprintf("%q is not an exact version", l.Agents[k].Version))
		}
	}
	for _, k := range keys(l.Images) {
		p := l.Images[k]
		if !(k == "runtime" && p.Digest == "") && !digestRe.MatchString(p.Digest) {
			bad("images."+k+".digest", fmt.Sprintf("%q is not a sha256 digest", p.Digest))
		}
		if p.Dockerfile != "" && !digestRe.MatchString(p.Dockerfile) {
			bad("images."+k+".dockerfile", "not a sha256 hash")
		}
		if p.Context != "" && !digestRe.MatchString(p.Context) {
			bad("images."+k+".context", "not a sha256 hash")
		}
	}
	for _, k := range keys(l.Skills) {
		if !commitRe.MatchString(l.Skills[k].Commit) {
			bad("skills."+k+".commit", fmt.Sprintf("%q is not a full commit id", l.Skills[k].Commit))
		}
		if !digestRe.MatchString(l.Skills[k].SHA256) {
			bad("skills."+k+".sha256", "not a sha256 hash")
		}
	}
	for _, k := range keys(l.Packages) {
		if l.Packages[k].Version == "" {
			bad("packages."+k+".version", "missing version")
		}
	}
	for _, k := range keys(l.Files) {
		if !digestRe.MatchString(l.Files[k]) {
			bad("files."+k, "not a sha256 hash")
		}
	}
	return vs
}

func trimV(v string) string {
	if len(v) > 0 && v[0] == 'v' {
		return v[1:]
	}
	return v
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
