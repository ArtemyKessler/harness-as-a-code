package incontainer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// SeedFile is one workspace.seed entry: a file of the host working copy (From)
// copied once into the agent's clone (To).
type SeedFile struct{ From, To string }

// CloneOptions say how to create the agent's clone in the workspace volume.
type CloneOptions struct {
	Dir      string // the workspace volume (/workspace)
	HostRepo string // the host's common git dir, read-only (/host-repo)
	Branch   string // the host working copy's branch; "" when detached
	Commit   string // the host working copy's HEAD
	SeedDir  string // host copies of the seed sources (/run/hac/seed)
	Seed     []SeedFile
	Stdout   io.Writer
}

// CloneCreated starts the line clone-init prints when it created the clone (hac up journals it).
const CloneCreated = "created the agent clone"

// cloneDoneKey is set in the clone's config as clone-init's last step.
const cloneDoneKey = "hac.cloneinit"

// cloneTmp is where git clones before the .git dir moves into Dir: Dir is never empty
// (dependency volumes are mounted inside it), and git clone refuses a non-empty directory.
const cloneTmp = ".hac-clone"

// CloneInit creates the agent's clone of the host repository in o.Dir. A clone that
// already exists is left untouched: it holds the agent's work.
func CloneInit(ctx context.Context, o CloneOptions) error {
	if _, err := os.Lstat(filepath.Join(o.Dir, ".git")); err == nil {
		if done, _ := runGit(ctx, o.Dir, "config", "--get", cloneDoneKey); done == "true" {
			return nil
		}
		// an earlier clone-init died part way; no agent ran on it (hac up stopped), start over
		if err := os.RemoveAll(filepath.Join(o.Dir, ".git")); err != nil {
			return err
		}
	}
	tmp := filepath.Join(o.Dir, cloneTmp)
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if _, err := runGit(ctx, o.Dir, "clone", "-q", "--no-hardlinks", "--no-checkout", "--origin", "host", o.HostRepo, tmp); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(tmp, ".git"), filepath.Join(o.Dir, ".git")); err != nil {
		return err
	}
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	for _, kv := range [][2]string{{"core.autocrlf", "false"}, {"core.symlinks", "true"}} {
		if _, err := runGit(ctx, o.Dir, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	if o.Branch != "" {
		if _, err := runGitEnv(ctx, o.Dir, noSmudge, "checkout", "-q", "-f", "-B", o.Branch, o.Commit); err != nil {
			return err
		}
		if _, err := runGit(ctx, o.Dir, "rev-parse", "--verify", "-q", "refs/remotes/host/"+o.Branch); err == nil {
			if _, err := runGit(ctx, o.Dir, "branch", "-q", "--set-upstream-to", "host/"+o.Branch); err != nil {
				return err
			}
		}
	} else if _, err := runGitEnv(ctx, o.Dir, noSmudge, "checkout", "-q", "-f", "--detach", o.Commit); err != nil {
		return err
	}
	if err := initSubmodules(ctx, o); err != nil {
		return err
	}
	copyLFS(ctx, o)
	if err := seedFiles(o); err != nil {
		return err
	}
	if _, err := runGit(ctx, o.Dir, "config", cloneDoneKey, "true"); err != nil {
		return err
	}
	at := o.Branch
	if at == "" {
		at = "detached HEAD"
	}
	fmt.Fprintf(o.Stdout, "%s on %s at %.12s\n", CloneCreated, at, o.Commit)
	return nil
}

// noSmudge keeps a git-lfs installed in the global or system git config from fetching LFS
// objects during checkout (there is no network, and the host may lack some): copyLFS
// brings the objects from the host copy and checks them out afterwards.
var noSmudge = []string{"GIT_LFS_SKIP_SMUDGE=1"}

// initSubmodules checks out the submodules the host has checked out, from the host's
// modules/ (no network); the others stay uninitialized with a warning.
func initSubmodules(ctx context.Context, o CloneOptions) error {
	if _, err := os.Lstat(filepath.Join(o.Dir, ".gitmodules")); err != nil {
		return nil
	}
	list, _ := runGit(ctx, o.Dir, "config", "-f", ".gitmodules", "--get-regexp", `^submodule\..*\.path$`)
	for _, line := range strings.Split(list, "\n") {
		key, p, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, "submodule."), ".path")
		src := filepath.Join(o.HostRepo, "modules", filepath.FromSlash(name))
		if st, err := os.Stat(src); err != nil || !st.IsDir() || !filepath.IsLocal(filepath.FromSlash(name)) {
			fmt.Fprintf(o.Stdout, "warning: submodule %s left uninitialized: not checked out on the host\n", name)
			continue
		}
		if _, err := runGit(ctx, o.Dir, "submodule", "init", "-q", "--", p); err != nil {
			return err
		}
		// only in the clone's config: the submodule comes from the host copy, never the network
		if _, err := runGit(ctx, o.Dir, "config", "submodule."+name+".url", src); err != nil {
			return err
		}
		if _, err := runGitEnv(ctx, o.Dir, noSmudge, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--", p); err != nil {
			return err
		}
	}
	return nil
}

// copyLFS copies the LFS objects of the checked-out pointers from the host and checks them
// out. Without git-lfs, or with an object missing on the host, files stay pointers.
func copyLFS(ctx context.Context, o CloneOptions) {
	attrs, err := os.ReadFile(filepath.Join(o.Dir, ".gitattributes"))
	if err != nil || !strings.Contains(string(attrs), "filter=lfs") {
		return
	}
	warn := func() { fmt.Fprintln(o.Stdout, "warning: LFS objects left as pointers") }
	if _, err := runGit(ctx, o.Dir, "lfs", "version"); err != nil {
		warn()
		return
	}
	if _, err := runGit(ctx, o.Dir, "lfs", "install", "--local"); err != nil {
		warn()
		return
	}
	files, err := runGit(ctx, o.Dir, "lfs", "ls-files", "--long")
	if err != nil {
		warn()
		return
	}
	missing := false
	for _, line := range strings.Split(files, "\n") {
		oid, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		if len(oid) != 64 || strings.Trim(oid, "0123456789abcdef") != "" {
			continue
		}
		rel := filepath.Join("lfs", "objects", oid[0:2], oid[2:4], oid)
		if err := copyFile(filepath.Join(o.HostRepo, rel), filepath.Join(o.Dir, ".git", rel)); err != nil {
			missing = true
		}
	}
	if _, err := runGit(ctx, o.Dir, "lfs", "checkout"); err != nil || missing {
		warn()
	}
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}

// seedFiles copies each seed source the host had into the clone, unless the clone already
// has that file. Both sides are opened as roots: no symlink leads outside them.
func seedFiles(o CloneOptions) error {
	if len(o.Seed) == 0 {
		return nil
	}
	dst, err := os.OpenRoot(o.Dir)
	if err != nil {
		return err
	}
	defer dst.Close()
	var src *os.Root
	if o.SeedDir != "" {
		if src, err = os.OpenRoot(o.SeedDir); err == nil {
			defer src.Close()
		}
	}
	for _, s := range o.Seed {
		if _, err := dst.Lstat(s.To); err == nil {
			continue
		}
		if src == nil {
			fmt.Fprintf(o.Stdout, "warning: seed %s not found on the host\n", s.From)
			continue
		}
		st, err := src.Lstat(s.From)
		if err != nil || !st.Mode().IsRegular() {
			fmt.Fprintf(o.Stdout, "warning: seed %s not found on the host\n", s.From)
			continue
		}
		in, err := src.Open(s.From)
		if err != nil {
			return err
		}
		err = writeSeed(dst, s.To, in, st.Mode().Perm()&0o111 != 0)
		in.Close()
		if err != nil {
			return fmt.Errorf("seed %s: %w", s.To, err)
		}
	}
	return nil
}

func writeSeed(root *os.Root, to string, in io.Reader, exec bool) error {
	dir := ""
	for _, part := range strings.Split(path.Dir(to), "/") {
		if part == "." {
			continue
		}
		dir = path.Join(dir, part)
		if err := root.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	mode := os.FileMode(0o644)
	if exec {
		mode = 0o755
	}
	out, err := root.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
