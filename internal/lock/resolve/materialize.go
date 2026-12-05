package resolve

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type treeEntry struct {
	mode, sha, path string
}

// Materialize writes the skills of a locked git commit into dst/<skill>/ and returns their names.
// Content is verified against the lock hash and copied as raw blobs (git cat-file), so no
// checkout settings (autocrlf, symlinks, attributes) can change it. Symlinks and submodules fail.
func Materialize(cacheDir, url, commit, wantSHA256, dst string) ([]string, error) {
	sum := sha256.Sum256([]byte(url))
	repo := filepath.Join(cacheDir, "repos", hex.EncodeToString(sum[:8]))
	if _, err := os.Stat(filepath.Join(repo, "HEAD")); err != nil {
		if err := os.MkdirAll(repo, 0o755); err != nil {
			return nil, err
		}
		if _, err := git(repo, "init", "-q", "--bare"); err != nil {
			return nil, err
		}
	}
	if _, err := git(repo, "cat-file", "-e", commit+"^{commit}"); err != nil {
		if _, err := git(repo, "fetch", "-q", "--depth", "1", "--", url, commit); err != nil {
			return nil, fmt.Errorf("skill %s: %w", url, err)
		}
	}
	tree, err := git(repo, "ls-tree", "-r", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256([]byte(tree + "\n"))
	if "sha256:"+hex.EncodeToString(h[:]) != wantSHA256 {
		return nil, fmt.Errorf("skill %s: content does not match harness.lock (run hac lock)", url)
	}
	raw, err := git(repo, "ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	var entries []treeEntry
	for _, rec := range strings.Split(raw, "\x00") {
		meta, p, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta)
		switch f[0] {
		case "120000":
			return nil, fmt.Errorf("skill %s: %s is a symlink; skills must not contain symlinks", url, p)
		case "160000":
			return nil, fmt.Errorf("skill %s: %s is a submodule; skills must not contain submodules", url, p)
		}
		entries = append(entries, treeEntry{mode: f[0], sha: f[2], path: p})
	}

	skills := map[string]string{} // skill name → path prefix in the tree ("" = root)
	for _, e := range entries {
		if e.path == "SKILL.md" {
			name := strings.TrimSuffix(path.Base(strings.TrimRight(url, "/")), ".git")
			skills = map[string]string{name: ""}
			break
		}
		if dir, file, ok := strings.Cut(e.path, "/"); ok && file == "SKILL.md" {
			skills[dir] = dir + "/"
		}
	}
	if len(skills) == 0 {
		return nil, fmt.Errorf("skill %s: no SKILL.md at the root or in a top-level folder", url)
	}
	names := make([]string, 0, len(skills))
	for n := range skills {
		names = append(names, n)
	}
	slices.Sort(names)

	if err := os.MkdirAll(dst, 0o755); err != nil {
		return nil, err
	}
	blobs, err := catBlobs(repo, entries)
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		final := filepath.Join(dst, n)
		if _, err := os.Lstat(final); err == nil {
			return nil, fmt.Errorf("skill %s: %s already exists", url, n)
		}
		tmp, err := os.MkdirTemp(dst, "."+n+"-")
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			rel, ok := strings.CutPrefix(e.path, skills[n])
			if !ok {
				continue
			}
			out := filepath.Join(tmp, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
				return nil, err
			}
			mode := os.FileMode(0o644)
			if e.mode == "100755" {
				mode = 0o755
			}
			if err := os.WriteFile(out, blobs[e.sha], mode); err != nil {
				return nil, err
			}
			_ = os.Chmod(out, mode) // umask-independent
		}
		if err := os.Chmod(tmp, 0o755); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, final); err != nil {
			return nil, err
		}
	}
	return names, nil
}

// catBlobs reads every blob of entries through one git cat-file --batch process.
func catBlobs(repo string, entries []treeEntry) (map[string][]byte, error) {
	var in bytes.Buffer
	for _, e := range entries {
		in.WriteString(e.sha + "\n")
	}
	cmd := exec.Command("git", "--git-dir", repo, "cat-file", "--batch")
	cmd.Stdin = &in
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git cat-file: %w", err)
	}
	rd := bufio.NewReader(bytes.NewReader(out))
	blobs := map[string][]byte{}
	for range entries {
		header, err := rd.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("git cat-file: %w", err)
		}
		f := strings.Fields(header)
		if len(f) != 3 || f[1] != "blob" {
			return nil, fmt.Errorf("git cat-file: unexpected %q", strings.TrimSpace(header))
		}
		size, _ := strconv.Atoi(f[2])
		data := make([]byte, size+1) // content + trailing LF
		if _, err := io.ReadFull(rd, data); err != nil {
			return nil, err
		}
		blobs[f[0]] = data[:size]
	}
	return blobs, nil
}
