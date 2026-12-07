package importer

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
)

// FileChoice is an untracked or ignored file that may go to workspace.seed.
type FileChoice struct {
	Path   string
	Secret bool
}

// skipDirs are dependency and cache directories never offered for the seed (§5.4).
var skipDirs = []string{"node_modules", ".venv", "venv", "target", "dist", "build", ".next", "__pycache__", ".pytest_cache",
	".gradle", ".cache", ".hac", ".git", ".tox", ".mypy_cache"}

// Untracked filters `git ls-files --others` output (and --ignored) down to the files worth asking about.
func Untracked(paths []string, volumes []string) []FileChoice {
	var out []FileChoice
	for _, p := range paths {
		p = path.Clean(strings.TrimPrefix(p, "./"))
		if p == "harness.local.yaml" || p == "hac-import-report.md" || strings.HasPrefix(p, "harness/local/") ||
			strings.HasPrefix(p, ".devcontainer/hac/") {
			continue
		}
		skip := false
		for _, seg := range strings.Split(path.Dir(p), "/") {
			if slices.Contains(skipDirs, seg) {
				skip = true
			}
		}
		for _, v := range volumes {
			v = strings.Trim(path.Clean(v), "/")
			if p == v || strings.HasPrefix(p, v+"/") || slices.Contains(strings.Split(path.Dir(p), "/"), v) {
				skip = true
			}
		}
		if !skip {
			out = append(out, FileChoice{Path: p, Secret: policy.SecretFileName(p)})
		}
	}
	return out
}

// ChooseSeed asks about each non-secret file (interactive) or lists them in the report.
func ChooseSeed(files []FileChoice, ask Asker, interactive bool) ([]string, []Note) {
	var seed []string
	var notes []Note
	for _, f := range files {
		switch {
		case f.Secret:
			notes = append(notes, Note{Origin: Origin{File: f.Path}, Text: fmt.Sprintf("%s похож на секрет и в workspace.seed не попадает: секреты приложения — этап 5c", f.Path)})
		case !interactive:
			notes = append(notes, Note{Origin: Origin{File: f.Path}, Text: fmt.Sprintf("%s не в git: если он нужен агенту, добавьте в workspace.seed", f.Path)})
		case ask.Choose(fmt.Sprintf("Файл %s не в git. Скопировать его в клон агента (workspace.seed)?", f.Path), []string{"в workspace.seed", "пропустить"}, 1) == 0:
			seed = append(seed, f.Path)
		}
	}
	return seed, notes
}
