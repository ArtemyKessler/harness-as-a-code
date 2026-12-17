// Package basectx lists, hashes and archives the build context of a runtime.base Dockerfile
// (CI design §5.1). The hash comes from the git index: blob ids and git modes are the same on
// every platform, so a Windows checkout with CRLF line endings hashes like Linux CI.
package basectx

import (
	"archive/tar"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"
)

// Source says where the context's files come from.
type Source int

const (
	Index    Source = iota // the git index (hac lock, CI)
	WorkTree               // tracked and untracked non-ignored files on disk (hac up --build)
)

// Entry is one file of the context.
type Entry struct {
	Path string // relative to the context, slash-separated
	Mode uint32 // 0o100644, 0o100755 or 0o120000
	Blob string // git blob id
	Size int64
}

// Context is a listed build context.
type Context struct {
	Repo       string // repository root
	Dir        string // context directory, repo-relative, slash-separated
	Dockerfile string // Dockerfile path relative to Dir
	Src        Source
	Entries    []Entry // sorted by Path
	links      map[string]string
	pm         *patternmatcher.PatternMatcher
}

var (
	ErrTooLarge = errors.New("build context is larger than 100 MiB")
	ErrEscape   = errors.New("symlink points outside the build context")
)

var maxContext int64 = 100 << 20

var zeroTime = time.Unix(0, 0).UTC()

// Load lists the context of dockerfile (repo-relative path) from src.
func Load(repoRoot, dockerfile string, src Source) (*Context, error) {
	dockerfile = path.Clean(filepath.ToSlash(dockerfile))
	dir := path.Dir(dockerfile)
	c := &Context{Repo: repoRoot, Dir: dir, Dockerfile: path.Base(dockerfile), Src: src, links: map[string]string{}}
	var entries []Entry
	var err error
	if src == Index {
		entries, err = c.listIndex()
	} else {
		entries, err = c.listWorkTree()
	}
	if err != nil {
		return nil, err
	}
	keep, err := c.filter(entries)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(keep, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })
	var total int64
	for _, e := range keep {
		if strings.ContainsFunc(e.Path, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return nil, fmt.Errorf("%s/%q: file names with a control character are not allowed in the build context", dir, e.Path)
		}
		total += e.Size
		if e.Mode == 0o120000 {
			target := c.links[e.Path]
			j := path.Clean(path.Join(path.Dir(e.Path), target))
			if path.IsAbs(target) || j == ".." || strings.HasPrefix(j, "../") {
				return nil, fmt.Errorf("%s/%s -> %s: %w", dir, e.Path, target, ErrEscape)
			}
		}
	}
	if total > maxContext {
		return nil, fmt.Errorf("%s: %w", dir, ErrTooLarge)
	}
	if !slices.ContainsFunc(keep, func(e Entry) bool { return e.Path == c.Dockerfile }) {
		return nil, fmt.Errorf("%s is not in the git index: commit or stage it", dockerfile)
	}
	c.Entries = keep
	return c, nil
}

func (c *Context) rel(p string) string {
	if c.Dir == "." {
		return p
	}
	return strings.TrimPrefix(p, c.Dir+"/")
}

func (c *Context) listIndex() ([]Entry, error) {
	out, err := c.git(nil, "ls-files", "-s", "-z", "--", c.Dir)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	var blobs []string
	for _, rec := range strings.Split(string(out), "\x00") {
		if rec == "" {
			continue
		}
		meta, p, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			return nil, fmt.Errorf("git ls-files: unexpected %q", rec)
		}
		var mode uint32
		fmt.Sscanf(f[0], "%o", &mode)
		if mode == 0o160000 {
			return nil, fmt.Errorf("%s: submodules are not supported in the build context", p)
		}
		entries = append(entries, Entry{Path: c.rel(p), Mode: mode, Blob: f[1]})
		blobs = append(blobs, f[1])
	}
	if len(blobs) == 0 {
		return nil, nil
	}
	sizes, err := c.git([]byte(strings.Join(blobs, "\n")+"\n"), "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return nil, err
	}
	for i, s := range strings.Fields(string(sizes)) {
		fmt.Sscanf(s, "%d", &entries[i].Size)
	}
	for _, e := range entries {
		if e.Mode == 0o120000 {
			b, err := c.git(nil, "cat-file", "blob", e.Blob)
			if err != nil {
				return nil, err
			}
			c.links[e.Path] = string(b)
		}
	}
	return entries, nil
}

func (c *Context) listWorkTree() ([]Entry, error) {
	out, err := c.git(nil, "ls-files", "-co", "--exclude-standard", "-z", "--", c.Dir)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var entries []Entry
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		full := filepath.Join(c.Repo, filepath.FromSlash(p))
		fi, err := os.Lstat(full)
		if errors.Is(err, os.ErrNotExist) {
			continue // deleted but still in the index
		}
		if err != nil {
			return nil, err
		}
		e := Entry{Path: c.rel(p), Mode: 0o100644}
		var body []byte
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			t, err := os.Readlink(full)
			if err != nil {
				return nil, err
			}
			e.Mode, body = 0o120000, []byte(filepath.ToSlash(t))
			c.links[e.Path] = string(body)
		case fi.Mode().IsRegular():
			if fi.Mode()&0o111 != 0 {
				e.Mode = 0o100755
			}
			if body, err = os.ReadFile(full); err != nil {
				return nil, err
			}
		default:
			continue
		}
		e.Size, e.Blob = int64(len(body)), blobID(body)
		entries = append(entries, e)
	}
	return entries, nil
}

// blobID is git's SHA-1 object id of a blob with content b.
func blobID(b []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(b))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

// filter applies <dir>/.dockerignore; the Dockerfile and .dockerignore always stay.
func (c *Context) filter(entries []Entry) ([]Entry, error) {
	var patterns []string
	for _, e := range entries {
		if e.Path == ".dockerignore" {
			b, err := c.read(e)
			if err != nil {
				return nil, err
			}
			if patterns, err = ignorefile.ReadAll(bytes.NewReader(b)); err != nil {
				return nil, fmt.Errorf("%s/.dockerignore: %w", c.Dir, err)
			}
		}
	}
	pm, err := patternmatcher.New(patterns)
	if err != nil {
		return nil, fmt.Errorf("%s/.dockerignore: %w", c.Dir, err)
	}
	c.pm = pm
	var keep []Entry
	for _, e := range entries {
		skip, err := c.ignored(e.Path)
		if err != nil {
			return nil, err
		}
		if !skip {
			keep = append(keep, e)
		}
	}
	return keep, nil
}

// Hash is "sha256:<hex>" over sorted lines "<git mode> <blob id>\t<path>\n".
func (c *Context) Hash() string {
	h := sha256.New()
	for _, e := range c.Entries {
		fmt.Fprintf(h, "%06o %s\t%s\n", e.Mode, e.Blob, e.Path)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// ignored reports whether .dockerignore excludes p (context-relative); the Dockerfile and
// .dockerignore always stay.
func (c *Context) ignored(p string) (bool, error) {
	if p == c.Dockerfile || p == ".dockerignore" || c.pm == nil {
		return false, nil
	}
	return c.pm.MatchesOrParentMatches(p)
}

// Dirty reports whether the working tree differs from the index inside the context:
// modified tracked files or untracked non-ignored files that .dockerignore keeps.
func (c *Context) Dirty() (bool, error) {
	changed, err := c.git(nil, "diff", "--name-only", "-z", "--", c.Dir)
	if err != nil {
		return false, err
	}
	untracked, err := c.git(nil, "ls-files", "-o", "--exclude-standard", "-z", "--", c.Dir)
	if err != nil {
		return false, err
	}
	for _, p := range strings.Split(string(changed)+"\x00"+string(untracked), "\x00") {
		if p == "" {
			continue
		}
		skip, err := c.ignored(c.rel(p))
		if err != nil {
			return false, err
		}
		if !skip {
			return true, nil
		}
	}
	return false, nil
}

func (c *Context) read(e Entry) ([]byte, error) {
	if c.Src == Index {
		return c.git(nil, "cat-file", "blob", e.Blob)
	}
	full := filepath.Join(c.Repo, filepath.FromSlash(path.Join(c.Dir, e.Path)))
	return os.ReadFile(full)
}

// WriteTar writes the context as a tar stream for docker build: modes 0644/0755 from the git
// mode, symlinks as links, mtime 0, owner 0.
func (c *Context) WriteTar(w io.Writer) error {
	tw := tar.NewWriter(w)
	for _, e := range c.Entries {
		h := &tar.Header{Name: e.Path, ModTime: zeroTime, Format: tar.FormatPAX}
		var body []byte
		switch e.Mode {
		case 0o120000:
			h.Typeflag, h.Linkname, h.Mode = tar.TypeSymlink, c.links[e.Path], 0o777
		default:
			b, err := c.read(e)
			if err != nil {
				return err
			}
			body, h.Typeflag, h.Size, h.Mode = b, tar.TypeReg, int64(len(b)), 0o644
			if e.Mode == 0o100755 {
				h.Mode = 0o755
			}
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := tw.Write(body); err != nil {
			return err
		}
	}
	return tw.Close()
}
