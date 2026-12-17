package cli

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/plan"
	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
)

func addCIPlan(group *cobra.Command, dir *string, d Deps, stdout io.Writer) {
	var base, format, out, fullOut string
	c := &cobra.Command{
		Use: "plan --base <git-ref>", Short: "Report how this branch changes the agent environment against the merge base", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			var buf bytes.Buffer
			if err := ciPlan(*dir, d, base, format, plan.MaxComment, &buf); err != nil {
				return err
			}
			if fullOut != "" {
				var full bytes.Buffer
				if err := ciPlan(*dir, d, base, format, 0, &full); err != nil {
					return err
				}
				if err := os.WriteFile(fullOut, full.Bytes(), 0o644); err != nil {
					return err
				}
			}
			if out == "" {
				_, err := stdout.Write(buf.Bytes())
				return err
			}
			return os.WriteFile(out, buf.Bytes(), 0o644)
		},
	}
	c.Flags().StringVar(&base, "base", "", "base branch or commit (e.g. origin/main)")
	c.Flags().StringVar(&format, "format", "markdown", "markdown or json")
	c.Flags().StringVar(&out, "out", "", "write the report to this file instead of stdout (cut to fit a PR comment)")
	c.Flags().StringVar(&fullOut, "full-out", "", "also write the whole, uncut report to this file")
	_ = c.MarkFlagRequired("base")
	group.AddCommand(c)
}

func ciGit(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return out, nil
}

func ciPlan(dir string, d Deps, base, format string, limit int, w io.Writer) error {
	if format != "markdown" && format != "json" {
		return fmt.Errorf("--format %s: use markdown or json", format)
	}
	revb, err := ciGit(dir, "merge-base", "HEAD", base)
	if err != nil {
		return err
	}
	rev := strings.TrimSpace(string(revb))
	meta := plan.ReportMeta{Base: base, BaseRev: rev, HacVersion: d.HacVersion, Limit: limit}

	tmp, err := os.MkdirTemp("", "hac-plan-base-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	arch := exec.Command("git", "-C", dir, "-c", "core.hooksPath=/dev/null", "-c", "core.autocrlf=false", "archive", "--format=tar", rev)
	pipe, err := arch.StdoutPipe()
	if err != nil {
		return err
	}
	if err := arch.Start(); err != nil {
		return err
	}
	xerr := extractTar(pipe, tmp)
	io.Copy(io.Discard, pipe)
	if err := arch.Wait(); err != nil {
		return fmt.Errorf("git archive %s: %w", rev, err)
	}
	if xerr != nil {
		return fmt.Errorf("base tree: %w", xerr)
	}

	var old plan.Snapshot
	if _, err := os.Stat(filepath.Join(tmp, "harness.yaml")); err != nil {
		meta.BaseNote = base + " has no harness.yaml: everything below is new"
	} else if snap, lockHash, err := teamSnapshot(tmp); err != nil {
		meta.BaseNote = "the harness on " + base + " could not be read by hac " + d.HacVersion + " (" + err.Error() + "): everything below is compared with an empty environment"
	} else {
		old, meta.LockBefore = snap, lockHash
	}
	snap, lockHash, err := teamSnapshot(dir)
	if err != nil {
		return err
	}
	meta.LockAfter = lockHash
	changes := plan.Diff(old, snap)
	if format == "json" {
		return plan.FormatJSONWithBase(w, changes, snap, base)
	}
	return plan.FormatMarkdown(w, changes, snap, meta)
}

// teamSnapshot builds the plan snapshot of the team layer in dir (the personal layer is hidden).
func teamSnapshot(dir string) (plan.Snapshot, string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return plan.Snapshot{}, "", err
	}
	defer root.Close()
	fsys := teamFS{root.FS()}
	r, vs, err := policy.Resolve(fsys)
	if err != nil {
		return plan.Snapshot{}, "", err
	}
	if len(vs) > 0 {
		var msgs []string
		for _, v := range vs {
			msgs = append(msgs, v.String())
		}
		return plan.Snapshot{}, "", errors.New(strings.Join(msgs, "; "))
	}
	l, err := readLock(dir)
	if err != nil {
		return plan.Snapshot{}, "", err
	}
	_, snap, err := build(r, fsys, l)
	if err != nil {
		return plan.Snapshot{}, "", err
	}
	lockHash := ""
	if b, err := os.ReadFile(filepath.Join(dir, "harness.lock")); err == nil {
		sum := sha256.Sum256(b)
		lockHash = "sha256:" + hex.EncodeToString(sum[:])
	}
	return snap, lockHash, nil
}

// teamFS hides the personal layer: CI reports on the team harness only.
type teamFS struct{ fs.FS }

func (t teamFS) Open(name string) (fs.File, error) {
	if path.Clean(name) == "harness.local.yaml" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return t.FS.Open(name)
}

// extractTar unpacks a git archive into dst, refusing names and links that leave it.
func extractTar(r io.Reader, dst string) error {
	inside := func(p string) bool {
		c := path.Clean(p)
		return p != "" && !path.IsAbs(p) && c != ".." && !strings.HasPrefix(c, "../")
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if !inside(h.Name) {
			return fmt.Errorf("%s: path outside the archive root", h.Name)
		}
		full := filepath.Join(dst, filepath.FromSlash(path.Clean(h.Name)))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(full, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(full, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, io.LimitReader(tr, 256<<20))
			f.Close()
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if !inside(path.Join(path.Dir(path.Clean(h.Name)), h.Linkname)) || path.IsAbs(h.Linkname) {
				return fmt.Errorf("%s -> %s: link outside the archive root", h.Name, h.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(h.Linkname, full); err != nil {
				return err
			}
		}
	}
}
