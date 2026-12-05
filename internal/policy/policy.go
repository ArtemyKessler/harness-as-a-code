// Package policy holds static checks over a resolved harness (spec §7.4).
package policy

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"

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
