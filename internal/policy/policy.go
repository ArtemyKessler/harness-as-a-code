// Package policy holds static checks over a resolved harness (spec §7.4).
package policy

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var pinnedImage = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

var wildcardExec = regexp.MustCompile(`^Bash$|^Bash\([^)]*[*?][^)]*\)$`)

// protected reports whether a repository path is read-only for the agent (render.ProtectedPaths).
func protected(p string) bool {
	for _, pat := range render.ProtectedPaths {
		if ok, _ := doublestar.Match(pat, p); ok {
			return true
		}
	}
	return false
}

// Check returns policy violations for r. fsys is the repository root.
func Check(r *spec.Resolved, fsys fs.FS) []spec.Violation {
	var vs []spec.Violation
	add := func(rule, path, msg string) { vs = append(vs, spec.Violation{Rule: rule, Path: path, Msg: msg}) }
	e := r.Effective

	for _, a := range e.Permissions.Allow {
		if wildcardExec.MatchString(a) {
			add("policy.wildcard-exec", "permissions.allow", fmt.Sprintf("%q allows arbitrary execution", a))
		}
	}
	names := make([]string, 0, len(e.MCP))
	for n := range e.MCP {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		if e.MCP[n].Network == nil {
			add("policy.mcp-network", "mcp."+n+".network", "network must be declared explicitly (use [] for none)")
		}
	}
	for _, n := range names {
		m := e.MCP[n]
		if r.Origin["mcp."+n] == spec.LayerLocal && m.Image != "" && !pinnedImage.MatchString(m.Image) {
			add("local.unpinned", "mcp."+n+".image", "personal MCP images are not locked: pin them as image@sha256:<digest>")
		}
	}
	dests := func(field string, list []string) {
		for i, d := range list {
			if _, err := spec.ParseDest(d); err != nil {
				add("network.invalid", fmt.Sprintf("%s[%d]", field, i), err.Error())
			}
		}
	}
	dests("network.egress", e.Network.Egress)
	dests("network.registries", e.Network.Registries)
	for _, n := range names {
		if _, err := spec.MCPServiceName(n); err != nil {
			add("policy.mcp-name", "mcp."+n, err.Error())
		}
		if n == render.HarnessMCP {
			add("policy.mcp-name", "mcp."+n, "reserved for the hac harness MCP")
		}
		if nw := e.MCP[n].Network; nw != nil {
			dests("mcp."+n+".network", *nw)
		}
	}
	for _, h := range e.Network.Registries {
		if slices.Contains(e.Network.Egress, h) {
			add("policy.registry-in-egress", "network.egress", fmt.Sprintf("%s is a registry: list it only under network.registries (read-only)", h))
		}
	}

	src := func(field, p string) {
		if !protected(p) {
			add("policy.unprotected-source", field, fmt.Sprintf("%s is outside the read-only harness paths; move it under harness/", p))
		}
	}
	for _, p := range r.Expanded.Instructions {
		src("instructions", p)
	}
	for _, p := range r.Expanded.Skills {
		if !spec.IsRemote(p) {
			src("skills", p)
		}
	}
	for _, n := range names {
		if c := e.MCP[n].Command; c != "" {
			src("mcp."+n+".command", path.Clean(c))
		}
	}
	for _, h := range e.Hooks.PreTool {
		src("hooks.pre_tool", path.Clean(h.Run))
	}

	for i, sd := range e.Workspace.Seed {
		field := fmt.Sprintf("workspace.seed[%d]", i)
		for _, p := range []string{sd.From, sd.To} {
			if msg := seedPathProblem(p); msg != "" {
				add("policy.seed-path", field, fmt.Sprintf("%s: %s", p, msg))
			}
		}
		// .env.example → .env is fine: the destination is judged together with its source
		if secretName(sd.From) || (secretName(sd.To) && !safeTemplate(sd.From)) {
			add("policy.seed-secret", field, fmt.Sprintf("%s looks like a secret file: secrets never go to the agent (spec §7.3); declare a secret source instead", sd.From))
		}
	}

	files := []string{"harness.yaml", "harness.local.yaml"}
	_ = fs.WalkDir(fsys, "harness", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	for _, f := range files {
		b, err := fs.ReadFile(fsys, f)
		if err != nil {
			continue
		}
		if containsSecret(b) {
			add("policy.secret-literal", f, "looks like a credential; use a secret source instead")
		}
	}
	sort.SliceStable(vs, func(i, j int) bool { return vs[i].Path < vs[j].Path })
	return vs
}

// secretFilePatterns are base names that look like secret files (agent clone design §4.5).
var secretFilePatterns = []string{".env", ".env.*", "*.pem", "*.key", "id_*", "*secret*", "*credential*", "*.p12", "*.pfx"}

// safeTemplates are .env files meant to be committed: allowed as a seed source.
var safeTemplates = []string{".env.example", ".env.sample", ".env.template"}

func safeTemplate(p string) bool {
	return slices.Contains(safeTemplates, strings.ToLower(path.Base(p)))
}

// secretName reports whether p looks like a secret file (safe templates do not).
func secretName(p string) bool {
	b := strings.ToLower(path.Base(p))
	if safeTemplate(p) {
		return false
	}
	for _, pat := range secretFilePatterns {
		if ok, _ := path.Match(pat, b); ok {
			return true
		}
	}
	return false
}

// seedPathProblem rejects seed paths outside the repository or inside harness, git or hac state.
func seedPathProblem(p string) string {
	c := path.Clean(p)
	switch {
	case p == "" || path.IsAbs(p) || strings.Contains(p, "\\"):
		return "must be a relative path inside the repository"
	case c == ".." || strings.HasPrefix(c, "../"):
		return "leaves the repository"
	case c == ".git" || strings.HasPrefix(c, ".git/") || c == ".hac" || strings.HasPrefix(c, ".hac/"):
		return "is git or hac state"
	case protected(c):
		return "is a harness path; harness files come from git, not from seed"
	}
	return ""
}
