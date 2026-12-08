// Package version holds the hac build version (set with -ldflags -X).
package version

import (
	"fmt"

	"github.com/Masterminds/semver/v3"
)

// Version is the running hac version; "dev" for local builds.
var Version = "dev"

// RuntimeImage is the image holding the linux hac binary copied into sandbox containers
// (built by `make runtime-image`; release builds set a digest-pinned ref).
var RuntimeImage = "hac-runtime:dev"

// Compatible reports whether a running hac may use a lock written by lockVer:
// major.minor must match (spec Q14). A "dev" build is always allowed.
func Compatible(lockVer, running string) error {
	if running == "dev" {
		return nil
	}
	lv, err := semver.NewVersion(lockVer)
	if err != nil {
		return fmt.Errorf("lock hac version %q: %w", lockVer, err)
	}
	rv, err := semver.NewVersion(running)
	if err != nil {
		return fmt.Errorf("hac version %q: %w", running, err)
	}
	if lv.Major() != rv.Major() || lv.Minor() != rv.Minor() {
		return fmt.Errorf("harness.lock was written by hac %s, this is hac %s: install hac %d.%d.x (install.sh --version)", lockVer, running, lv.Major(), lv.Minor())
	}
	return nil
}
