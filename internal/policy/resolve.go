package policy

import (
	"io/fs"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Resolve loads harness.yaml and the optional harness.local.yaml from fsys,
// merges them and runs the policy checks.
func Resolve(fsys fs.FS) (*spec.Resolved, []spec.Violation, error) {
	team, err := spec.Load(fsys, "harness.yaml")
	if err != nil {
		return nil, nil, err
	}
	var local *spec.LoadResult
	if _, err := fs.Stat(fsys, "harness.local.yaml"); err == nil {
		if local, err = spec.Load(fsys, "harness.local.yaml"); err != nil {
			return nil, nil, err
		}
	}
	r, vs := spec.Merge(team, local)
	vs = append(vs, Check(r, fsys)...)
	return r, vs, nil
}
