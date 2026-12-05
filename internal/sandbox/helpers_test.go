package sandbox

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var update = flag.Bool("update", false, "rewrite golden files")

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(p, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from golden:\n%s", name, got)
	}
}

func resolved(t *testing.T, team string, local string) *spec.Resolved {
	t.Helper()
	fsys := fstest.MapFS{"harness.yaml": {Data: []byte(team)}}
	lr, err := spec.Load(fsys, "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var loc *spec.LoadResult
	if local != "" {
		fsys["harness.local.yaml"] = &fstest.MapFile{Data: []byte(local)}
		if loc, err = spec.Load(fsys, "harness.local.yaml"); err != nil {
			t.Fatal(err)
		}
	}
	r, vs := spec.Merge(lr, loc)
	if len(vs) != 0 {
		t.Fatal(vs)
	}
	return r
}
