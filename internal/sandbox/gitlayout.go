package sandbox

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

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

func rel(abs string) string { return strings.TrimPrefix(path.Clean(abs), "/") }
