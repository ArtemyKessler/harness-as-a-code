package render

import (
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestCopySkillsRemoteIsSilent(t *testing.T) {
	r := &spec.Resolved{Expanded: spec.Expanded{Skills: []string{"git+https://example.com/s@v1"}}}
	out := FileSet{}
	warns, err := CopySkills(r, nil, "codex", "/skills", out)
	if err != nil || len(warns) != 0 || len(out) != 0 {
		t.Fatalf("warns=%v err=%v out=%v (git skills are materialized by hac up)", warns, err, out)
	}
}
