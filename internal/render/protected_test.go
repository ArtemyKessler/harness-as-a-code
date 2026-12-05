package render

import (
	"testing"

	"github.com/bmatcuk/doublestar/v4"
)

func TestProtectedIDEPaths(t *testing.T) {
	for _, p := range []string{".vscode/tasks.json", "sub/.devcontainer/devcontainer.json", ".devcontainer.json", ".devcontainer/hac/devcontainer.json"} {
		hit := false
		for _, pat := range ProtectedPaths {
			if ok, _ := doublestar.Match(pat, p); ok {
				hit = true
			}
		}
		if !hit {
			t.Errorf("%s is not protected", p)
		}
	}
}
