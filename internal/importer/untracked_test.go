package importer

import (
	"slices"
	"testing"
)

func TestUntrackedFilters(t *testing.T) {
	got := Untracked([]string{"node_modules/a", ".venv/x", "local.conf", ".env", ".env.example", "certs/dev.pem",
		"notes/todo.md", "harness/local/x", "web/node_modules/b", "cache/y", "harness.local.yaml", "hac-import-report.md", ".hac/state"}, []string{"cache"})
	want := []FileChoice{{Path: "local.conf"}, {Path: ".env", Secret: true}, {Path: ".env.example"}, {Path: "certs/dev.pem", Secret: true}, {Path: "notes/todo.md"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestChooseSeedInteractive(t *testing.T) {
	yes := answers{0}
	seed, notes := ChooseSeed([]FileChoice{{Path: "local.conf"}, {Path: ".env", Secret: true}}, &yes, true)
	if !slices.Equal(seed, []string{"local.conf"}) || len(notes) != 1 || !hasNote(notes, ".env") || !hasNote(notes, "5c") {
		t.Fatalf("seed %v notes %+v", seed, notes)
	}
}

func TestChooseSeedNonInteractive(t *testing.T) {
	seed, notes := ChooseSeed([]FileChoice{{Path: "local.conf"}, {Path: ".env", Secret: true}}, Defaults{}, false)
	if len(seed) != 0 || len(notes) != 2 {
		t.Fatalf("seed %v notes %+v", seed, notes)
	}
}
