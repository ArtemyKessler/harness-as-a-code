package incontainer

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

// Review I3: a session that does not start through hac run (ssh from Claude Desktop, an IDE
// terminal) must not start on harness files nobody reviewed.
func TestNewHarnessPaths(t *testing.T) {
	ws := fstest.MapFS{
		"harness.yaml":                    {Data: []byte("x")},
		"sub/.claude/settings.json":       {Data: []byte("{}")},
		".hac/compose.yaml":               {Data: []byte("generated")},
		"src/main.go":                     {Data: []byte("x")},
		"node_modules/pkg/.claude/x.json": {Data: []byte("{}")},
		".git/hooks/pre-push":             {Data: []byte("x")},
	}
	got, err := NewHarnessPaths(ws, map[string]string{"harness.yaml": "sha256:1"}, []string{"node_modules"})
	if err != nil || !reflect.DeepEqual(got, []string{"sub/.claude/settings.json"}) {
		t.Fatalf("%v %v", got, err)
	}
}

func TestCheckHarnessRefuses(t *testing.T) {
	dir := t.TempDir()
	bl := filepath.Join(dir, "baseline.json")
	os.WriteFile(bl, []byte(`{"harness.yaml":"sha256:1"}`), 0o644)
	ws := fstest.MapFS{"harness.yaml": {Data: []byte("x")}, "AGENTS.md": {Data: []byte("new")}}
	err := CheckHarness(ws, bl, nil)
	if err == nil || !strings.Contains(err.Error(), "AGENTS.md") || !strings.Contains(err.Error(), "hac up --accept-changes") {
		t.Fatalf("%v", err)
	}
	if err := CheckHarness(fstest.MapFS{"harness.yaml": {Data: []byte("x")}}, bl, nil); err != nil {
		t.Fatal(err)
	}
	if err := CheckHarness(ws, filepath.Join(dir, "missing.json"), nil); err == nil {
		t.Fatal("a missing baseline must refuse (fail closed)")
	}
}

func TestWorkspaceVolumes(t *testing.T) {
	t.Setenv(VolumesEnv, "/workspace/node_modules:/home/agent/.cache:/workspace/web/node_modules")
	if got := WorkspaceVolumes(); !reflect.DeepEqual(got, []string{"node_modules", "web/node_modules"}) {
		t.Fatal(got)
	}
}
