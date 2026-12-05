// Package policy holds static checks over a resolved harness (spec §7.4).
package policy

import (
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"sort"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var wildcardExec = regexp.MustCompile(`^Bash\((\*|[^)]*:\*|[^)]* \*)\)$`)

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
	for _, h := range e.Network.Registries {
		if slices.Contains(e.Network.Egress, h) {
			add("policy.registry-in-egress", "network.egress", fmt.Sprintf("%s is a registry: list it only under network.registries (read-only)", h))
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
