package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// ProjectName derives the compose project name from the absolute repository root.
func ProjectName(absRoot string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(filepath.Base(absRoot)) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 20 {
		slug = strings.Trim(slug[:20], "-")
	}
	if slug == "" {
		slug = "repo"
	}
	sum := sha256.Sum256([]byte(absRoot))
	return "hac-" + slug + "-" + hex.EncodeToString(sum[:4])
}

// StateDir is where hac keeps per-sandbox host state (secrets, pki, ssh, state.json).
func StateDir(cacheHome, project string) string {
	return filepath.Join(cacheHome, "hac", project)
}
