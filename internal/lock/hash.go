package lock

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// HashFile returns "sha256:<hex>" of a file's content.
func HashFile(fsys fs.FS, p string) (string, error) {
	b, err := fs.ReadFile(fsys, p)
	if err != nil {
		return "", err
	}
	return HashBytes(b), nil
}

// HashBytes is "sha256:<hex>" of b.
func HashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// HashTree hashes every file under dir: sorted lines "<relative path>\x00<file sha256>\n".
// Modes, times and empty directories do not count, so the hash is portable across systems.
func HashTree(fsys fs.FS, dir string) (string, error) {
	var lines []string
	err := fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		h := "symlink" // never follow links: their targets may be outside the tree or machine-specific
		if d.Type()&fs.ModeSymlink == 0 {
			if h, err = HashFile(fsys, p); err != nil {
				return err
			}
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(p, dir), "/")
		if dir == "." {
			rel = p
		}
		if rel == "" {
			rel = path.Base(p)
		}
		lines = append(lines, rel+"\x00"+h+"\n")
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("hash %s: %w", dir, err)
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "")))
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
