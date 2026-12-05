// Package rendertest holds golden-file helpers shared by agent renderer tests.
package rendertest

import (
	"bytes"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var update = flag.Bool("update", false, "rewrite golden files")

// Resolve loads harness.yaml (and harness.local.yaml if present) from dir and merges them.
func Resolve(t *testing.T, dir string) (*spec.Resolved, fs.FS) {
	t.Helper()
	fsys := os.DirFS(dir)
	team, err := spec.Load(fsys, "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var local *spec.LoadResult
	if _, err := fs.Stat(fsys, "harness.local.yaml"); err == nil {
		if local, err = spec.Load(fsys, "harness.local.yaml"); err != nil {
			t.Fatal(err)
		}
	}
	r, vs := spec.Merge(team, local)
	if len(vs) != 0 {
		t.Fatal(vs)
	}
	return r, fsys
}

// Golden compares files with the tree under goldenDir (container paths without the leading slash).
func Golden(t *testing.T, goldenDir string, files render.FileSet) {
	t.Helper()
	if *update {
		_ = os.RemoveAll(goldenDir)
		for p, b := range files {
			dst := filepath.Join(goldenDir, filepath.FromSlash(strings.TrimPrefix(p, "/")))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	want := map[string][]byte{}
	_ = filepath.WalkDir(goldenDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(goldenDir, p)
		b, _ := os.ReadFile(p)
		want["/"+filepath.ToSlash(rel)] = b
		return nil
	})
	var keys []string
	for k := range want {
		keys = append(keys, k)
	}
	for k := range files {
		if _, ok := want[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		got, okG := files[k]
		exp, okW := want[k]
		switch {
		case !okG:
			t.Errorf("missing file %s", k)
		case !okW:
			t.Errorf("unexpected file %s", k)
		case !bytes.Equal(got, exp):
			t.Errorf("%s differs:\n--- got ---\n%s\n--- want ---\n%s", k, got, exp)
		}
	}
}
