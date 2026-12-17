package policy

import (
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
	"github.com/google/go-containerregistry/pkg/name"
)

// checkRuntime checks runtime.base, runtime.image and runtime.attest (CI design §5.2, §5.4).
func checkRuntime(rt spec.Runtime) []spec.Violation {
	var vs []spec.Violation
	add := func(rule, p, msg string) { vs = append(vs, spec.Violation{Rule: rule, Path: p, Msg: msg}) }
	switch {
	case rt.Base == "" && rt.Image != "":
		add("runtime.image", "runtime.image", "runtime.image needs runtime.base (the Dockerfile CI builds)")
	case rt.Base != "" && rt.Image == "":
		add("runtime.image", "runtime.image", "runtime.base needs runtime.image: the registry repository CI publishes the base image to, e.g. ghcr.io/<owner>/<repo>/hac-base")
	case rt.Image != "":
		if strings.ContainsAny(rt.Image, "@") || strings.Contains(rt.Image[strings.LastIndex(rt.Image, "/")+1:], ":") {
			add("runtime.image", "runtime.image", "runtime.image is a repository without tag or digest; hac tags it by the build-context hash")
		} else if _, err := name.NewRepository(rt.Image, name.StrictValidation); err != nil {
			add("runtime.image", "runtime.image", "not a registry repository: "+err.Error())
		}
	}
	if rt.Base != "" && spec.ContextDir(rt.Base) == "." {
		add("runtime.context", "runtime.base", "the Dockerfile's directory is its build context and cannot be the repository root; move it, e.g. to harness/runtime/Dockerfile")
	}
	if rt.Attest && !strings.HasPrefix(rt.Image, "ghcr.io/") {
		add("runtime.attest", "runtime.attest", "attestations are checked for ghcr.io images only")
	}
	return vs
}
