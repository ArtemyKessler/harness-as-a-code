package claudecode

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render/rendertest"
)

var cases = []string{"minimal", "full", "local-layer"}

func TestRenderGolden(t *testing.T) {
	for _, c := range cases {
		t.Run(c, func(t *testing.T) {
			r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", c))
			files, _, err := Render(r, fsys)
			if err != nil {
				t.Fatal(err)
			}
			rendertest.Golden(t, filepath.Join("testdata", "golden", c), files)
		})
	}
}

func TestRenderDeterministic(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "full"))
	a, _, _ := Render(r, fsys)
	b, _, _ := Render(r, fsys)
	if len(a) != len(b) {
		t.Fatal("different file count")
	}
	for k := range a {
		if !bytes.Equal(a[k], b[k]) {
			t.Fatalf("%s differs between renders", k)
		}
	}
}

func TestRenderCRLF(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "full"))
	files, _, _ := Render(r, fsys)
	if bytes.Contains(files["/etc/claude-code/CLAUDE.md"], []byte("\r")) {
		t.Fatal("CR in CLAUDE.md")
	}
}

func TestProtectedPathsDenied(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "minimal"))
	files, _, _ := Render(r, fsys)
	var s struct {
		Permissions struct{ Deny []string } `json:"permissions"`
	}
	if err := json.Unmarshal(files["/etc/claude-code/managed-settings.json"], &s); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Edit(//workspace/harness.yaml)", "Write(//workspace/.git/hooks/**)"} {
		if !slices.Contains(s.Permissions.Deny, want) {
			t.Errorf("deny lacks %s: %v", want, s.Permissions.Deny)
		}
	}
}

func TestManagedOnlyLocks(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "minimal"))
	files, _, _ := Render(r, fsys)
	var s map[string]any
	if err := json.Unmarshal(files["/etc/claude-code/managed-settings.json"], &s); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"allowManagedPermissionRulesOnly", "allowManagedHooksOnly"} {
		if s[k] != true {
			t.Errorf("%s = %v", k, s[k])
		}
	}
}
