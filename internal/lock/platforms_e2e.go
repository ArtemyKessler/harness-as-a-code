//go:build e2e

package lock

import (
	"os"
	"strings"
)

// RequiredPlatforms can be narrowed in e2e binaries, where QEMU is unavailable.
func RequiredPlatforms() []string {
	if p := os.Getenv("HAC_TEST_PLATFORMS"); p != "" {
		return strings.Split(p, ",")
	}
	return BasePlatforms
}
