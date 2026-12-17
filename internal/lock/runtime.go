package lock

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// RuntimeInput is what the caller computed about runtime.base: the build-context hash
// (basectx, from the git index). lock itself never runs git.
type RuntimeInput struct {
	Context string
}

// ImageInfo describes an image in a registry.
type ImageInfo struct {
	Digest    string            // manifest (index) digest
	Platforms []string          // "linux/amd64", ...
	Labels    map[string]string // identical across all platform images
}

var (
	ErrImageNotFound = errors.New("image not found")
	ErrImageMismatch = errors.New("image does not match the build context")
	// ErrImageNoAccess: the registry refused to read the tag (GHCR answers so for a package that
	// does not exist yet, too).
	ErrImageNoAccess = errors.New("registry refused access")
)

// BasePlatforms must all be present in the base image index (CI design §5.3).
var BasePlatforms = []string{"linux/amd64", "linux/arm64"}

// ContextLabel carries the build-context hash on the base image.
const ContextLabel = "dev.hac.context"

// BaseTag is the content-addressed tag of the base image built from context.
func BaseTag(image, context string) string {
	return image + ":ctx-" + strings.TrimPrefix(context, "sha256:")
}

// CheckImage accepts info only when it carries every base platform and the context label.
func CheckImage(info ImageInfo, context string) error {
	var miss []string
	for _, p := range RequiredPlatforms() {
		if !slices.Contains(info.Platforms, p) {
			miss = append(miss, "platform "+p)
		}
	}
	if got := info.Labels[ContextLabel]; got != context {
		miss = append(miss, fmt.Sprintf("label %s=%s (image has %q)", ContextLabel, context, got))
	}
	if len(miss) > 0 {
		return fmt.Errorf("%w: missing %s", ErrImageMismatch, strings.Join(miss, ", "))
	}
	return nil
}

func notBuilt(tag string) string {
	return "base image " + tag + " not built yet: wait for the CI job base-image, then run hac lock"
}

func pinRuntime(rt spec.Runtime, prev *Lock, res Resolvers, opt Options) (ImagePin, error) {
	if opt.Runtime == nil || opt.Runtime.Context == "" {
		return ImagePin{}, fmt.Errorf("runtime.base: build context hash not computed")
	}
	ctx := opt.Runtime.Context
	pin := ImagePin{Ref: path.Clean(rt.Base), Image: rt.Image, Context: ctx}
	if old := prev.Images["runtime"]; old.Context == ctx && old.Image == rt.Image && old.Digest != "" && !opt.Upgrade {
		pin.Digest = old.Digest
		return pin, nil
	}
	tag := BaseTag(rt.Image, ctx)
	if res.Image == nil {
		opt.Warn(notBuilt(tag))
		return pin, nil
	}
	info, err := res.Image(tag)
	switch {
	case errors.Is(err, ErrImageNotFound):
		opt.Warn(notBuilt(tag))
	case errors.Is(err, ErrImageNoAccess):
		opt.Warn(fmt.Sprintf("cannot read %s: not built yet, or no access (docker login %s with a token that can read packages)",
			tag, strings.SplitN(rt.Image, "/", 2)[0]))
	case err != nil:
		return ImagePin{}, fmt.Errorf("runtime.image %s: %w", tag, err)
	default:
		if err := CheckImage(info, ctx); err != nil {
			opt.Warn(fmt.Sprintf("base image %s not pinned: %v", tag, err))
		} else {
			pin.Digest = info.Digest
		}
	}
	return pin, nil
}

func onlyRuntime(t *spec.Harness, prev *Lock, res Resolvers, opt Options) (*Lock, map[string][]byte, error) {
	if t.Runtime.Base == "" {
		return nil, nil, fmt.Errorf("--only runtime: no runtime.base declared")
	}
	if prev.LockVersion == 0 {
		return nil, nil, fmt.Errorf("--only runtime needs an existing %s: run hac lock first", FileName)
	}
	b := prev.Marshal()
	l, err := Parse(b)
	if err != nil {
		return nil, nil, err
	}
	pin, err := pinRuntime(t.Runtime, prev, res, opt)
	if err != nil {
		return nil, nil, err
	}
	l.Images["runtime"] = pin
	return l, nil, nil
}

// VerifyRuntime checks the runtime pin of l against the declaration and the build-context hash
// the caller computed from the git index.
func VerifyRuntime(t *spec.Harness, l *Lock, context string) (vs []spec.Violation, warns []string) {
	if t.Runtime.Base == "" {
		return nil, nil
	}
	pin, ok := l.Images["runtime"]
	switch {
	case !ok || pin.Ref != path.Clean(t.Runtime.Base):
		vs = append(vs, spec.Violation{Rule: "lock.stale", Path: "runtime.base", Msg: "runtime image is not locked; run hac lock"})
	case pin.Context == "" && pin.Dockerfile != "":
		vs = append(vs, spec.Violation{Rule: "lock.legacy-runtime", Path: "runtime.base",
			Msg: "re-run hac lock (hac 0.2 hashes the whole build context)"})
	case pin.Image != t.Runtime.Image:
		vs = append(vs, spec.Violation{Rule: "lock.stale", Path: "runtime.image",
			Msg: fmt.Sprintf("lock has %s, declaration %s; run hac lock", pin.Image, t.Runtime.Image)})
	case pin.Context != context:
		vs = append(vs, spec.Violation{Rule: "lock.hash-mismatch", Path: spec.ContextDir(t.Runtime.Base),
			Msg: "build context changed since hac lock"})
	case pin.Digest == "":
		warns = append(warns, notBuilt(BaseTag(pin.Image, pin.Context)))
	}
	return vs, warns
}
