package incontainer

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// BaselineFile is the accepted harness baseline of the last hac up, mounted read-only.
const BaselineFile = "/etc/hac/baseline.json"

// generated paths are checked by hac drift on the host, not here.
var generatedPaths = []string{".hac/**", ".devcontainer/hac/**"}

// NewHarnessPaths walks the working copy and returns the protected paths that are not in the
// baseline: harness files created after hac up (existing ones are mounted read-only).
func NewHarnessPaths(ws fs.FS, baseline map[string]string, skip []string) ([]string, error) {
	match := func(pats []string, p string) bool {
		for _, pat := range pats {
			if ok, _ := doublestar.Match(pat, p); ok {
				return true
			}
		}
		return false
	}
	var out []string
	err := fs.WalkDir(ws, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if d.IsDir() {
			if p == ".git" || slices.Contains(skip, p) {
				return fs.SkipDir
			}
			return nil
		}
		if match(render.ProtectedPaths, p) && !match(generatedPaths, p) {
			if _, ok := baseline[p]; !ok {
				out = append(out, p)
			}
		}
		return nil
	})
	return out, err
}

// CheckHarness refuses to start an agent on harness files nobody reviewed (review I3): sessions
// over ssh or from an IDE terminal do not pass hac run's drift check on the host.
func CheckHarness(ws fs.FS, baselinePath string, skip []string) error {
	b, err := os.ReadFile(baselinePath)
	if err != nil {
		return fmt.Errorf("hac: no harness baseline (%v); run hac up on the host", err)
	}
	var bl map[string]string
	if err := json.Unmarshal(b, &bl); err != nil {
		return fmt.Errorf("hac: harness baseline: %w", err)
	}
	paths, err := NewHarnessPaths(ws, bl, skip)
	if err != nil {
		return err
	}
	if len(paths) > 0 {
		return fmt.Errorf("hac: harness files appeared since hac up and are not reviewed: %s\n"+
			"the agent cannot start until a human reviews them on the host (hac drift, then hac up --accept-changes)",
			strings.Join(paths, ", "))
	}
	return nil
}

// WorkspaceVolumes are the named volumes inside the working copy, relative to it (from HAC_VOLUMES).
func WorkspaceVolumes() []string {
	var out []string
	for _, v := range strings.Split(os.Getenv(VolumesEnv), ":") {
		if r, ok := strings.CutPrefix(v, render.Workspace+"/"); ok && r != "" {
			out = append(out, r)
		}
	}
	return out
}
