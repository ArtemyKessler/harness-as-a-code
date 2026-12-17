//go:build !e2e

package lock

// RequiredPlatforms are the platforms a base image must have.
func RequiredPlatforms() []string { return BasePlatforms }
