package harnessmcp

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
)

func TestOverlayDeleteAndReplace(t *testing.T) {
	base := fstest.MapFS{
		"harness.yaml":       {Data: []byte("old")},
		"harness/rules/a.md": {Data: []byte("a")},
		"harness/rules/b.md": {Data: []byte("b")},
	}
	o := Overlay(base, []requests.ChangeSpec{
		{Path: "harness.yaml", Content: "new"},
		{Path: "harness/rules/b.md", Delete: true},
		{Path: "harness/skills/x/SKILL.md", Content: "s"},
	})
	if b, _ := fs.ReadFile(o, "harness.yaml"); string(b) != "new" {
		t.Fatalf("replace: %q", b)
	}
	if _, err := fs.ReadFile(o, "harness/rules/b.md"); err == nil {
		t.Fatal("deleted file visible")
	}
	if b, _ := fs.ReadFile(o, "harness/rules/a.md"); string(b) != "a" {
		t.Fatal("base file lost")
	}
	ents, err := fs.ReadDir(o, "harness")
	if err != nil || len(ents) != 2 || ents[0].Name() != "rules" || ents[1].Name() != "skills" || !ents[1].IsDir() {
		t.Fatalf("readdir harness: %v %v", err, ents)
	}
	ents, _ = fs.ReadDir(o, "harness/rules")
	if len(ents) != 1 || ents[0].Name() != "a.md" {
		t.Fatalf("readdir rules: %v", ents)
	}
	if fi, err := fs.Stat(o, "harness/skills/x"); err != nil || !fi.IsDir() {
		t.Fatalf("synthetic dir: %v", err)
	}
	m, err := fs.Glob(o, "harness/skills/*/SKILL.md")
	if err != nil || len(m) != 1 {
		t.Fatalf("glob: %v %v", m, err)
	}
	if err := fstest.TestFS(o, "harness.yaml", "harness/rules/a.md", "harness/skills/x/SKILL.md"); err != nil {
		t.Fatal(err)
	}
}
