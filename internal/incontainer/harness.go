package incontainer

import (
	"os"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// BaselineFile is the accepted harness baseline of the last hac up, mounted read-only.
const BaselineFile = "/etc/hac/baseline.json"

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
