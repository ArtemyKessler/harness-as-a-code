package sandbox

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// GitLayout locates the git directories of a working copy on the host.
type GitLayout struct {
	DotGit    string // <root>/.git: the git dir (plain) or the "gitdir: …" file (worktree)
	GitDir    string // absolute host path
	CommonDir string // == GitDir for a plain repository
	Worktree  bool
	// WorktreeConfig: <GitDir>/config.worktree exists (read by git when extensions.worktreeConfig is on)
	WorktreeConfig bool
	// InGitDir, InCommonDir: where git inside the sandbox finds them (worktrees only). Equal to
	// the host paths for absolute links; relative links (worktree.useRelativePaths) resolve from
	// the in-container working copy (review I4).
	InGitDir, InCommonDir string
}

// ReadGitLayout reads <absRoot>/.git (a directory, or a "gitdir: <path>" file for a worktree).
// rootFS is the host file system rooted at "/" (os.DirFS("/") in production).
func ReadGitLayout(rootFS fs.FS, absRoot string) (GitLayout, error) {
	dotgit := path.Join(absRoot, ".git")
	st, err := fs.Stat(rootFS, rel(dotgit))
	if err != nil {
		return GitLayout{}, fmt.Errorf("%s is not a git working copy: %w", absRoot, err)
	}
	if st.IsDir() {
		return GitLayout{DotGit: dotgit, GitDir: dotgit, CommonDir: dotgit}, nil
	}
	b, err := fs.ReadFile(rootFS, rel(dotgit))
	if err != nil {
		return GitLayout{}, err
	}
	gd, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if !ok {
		return GitLayout{}, fmt.Errorf("%s: not a gitdir file", dotgit)
	}
	g := GitLayout{DotGit: dotgit, Worktree: true}
	if path.IsAbs(gd) {
		g.GitDir, g.InGitDir = path.Clean(gd), path.Clean(gd)
	} else {
		g.GitDir, g.InGitDir = path.Join(absRoot, gd), path.Join(render.Workspace, gd)
	}
	g.CommonDir, g.InCommonDir = g.GitDir, g.InGitDir
	if cd, err := fs.ReadFile(rootFS, rel(path.Join(g.GitDir, "commondir"))); err == nil {
		c := strings.TrimSpace(string(cd))
		if path.IsAbs(c) {
			g.CommonDir, g.InCommonDir = path.Clean(c), path.Clean(c)
		} else {
			g.CommonDir, g.InCommonDir = path.Join(g.GitDir, c), path.Join(g.InGitDir, c)
		}
	}
	if _, err := fs.Stat(rootFS, rel(path.Join(g.GitDir, "config.worktree"))); err == nil {
		g.WorktreeConfig = true
	}
	return g, nil
}

// GitBaseline hashes .git/config, .git/hooks/** of the common dir and, for a worktree,
// its config.worktree (spec Q1): keys are ".git/config", ".git/hooks/<f>", ".git/config.worktree".
func GitBaseline(rootFS fs.FS, g GitLayout) (Baseline, error) {
	out := Baseline{}
	add := func(abs, key string) error {
		h, err := lock.HashFile(rootFS, rel(abs))
		if err == nil {
			out[key] = h
		}
		return nil
	}
	_ = add(path.Join(g.CommonDir, "config"), ".git/config")
	// files that point git at another git dir or config (review C1)
	if g.Worktree {
		_ = add(path.Join(g.GitDir, "config.worktree"), ".git/config.worktree")
		_ = add(g.DotGit, ".git")
		_ = add(path.Join(g.GitDir, "commondir"), ".git/worktree/commondir")
		_ = add(path.Join(g.GitDir, "gitdir"), ".git/worktree/gitdir")
		// the common dir is writable in the sandbox; a commondir there redirects host git
		// in the main working copy (final review C1)
		_ = add(path.Join(g.CommonDir, "commondir"), ".git/common/commondir")
	} else {
		_ = add(path.Join(g.GitDir, "commondir"), ".git/commondir")
	}
	hooks := rel(path.Join(g.CommonDir, "hooks"))
	err := fs.WalkDir(rootFS, hooks, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == hooks {
				return fs.SkipAll
			}
			return err
		}
		key := ".git/hooks/" + strings.TrimPrefix(p, hooks+"/")
		if d.Type()&fs.ModeSymlink != 0 {
			out[key] = "symlink"
		} else if d.Type().IsRegular() {
			return add("/"+p, key)
		}
		return nil
	})
	return out, err
}

func rel(abs string) string { return strings.TrimPrefix(path.Clean(abs), "/") }
