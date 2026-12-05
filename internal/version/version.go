// Package version holds the hac build version (set with -ldflags -X).
package version

import (
	"fmt"

	"github.com/Masterminds/semver/v3"
)

// Version is the running hac version; "dev" for local builds.
var Version = "dev"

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
		return fmt.Errorf("harness.lock was written by hac %s, this is hac %s: run hac self-update", lockVer, running)
	}
	return nil
}
