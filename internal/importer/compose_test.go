package importer

import (
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
)

func composeFixture(t *testing.T) (ComposeDraft, []Note) {
	t.Helper()
	return ReadCompose(os.DirFS("testdata/compose"))
}

func noteHas(ns []Note, sub string) bool {
	return slices.ContainsFunc(ns, func(n Note) bool { return strings.Contains(n.Text, sub) })
}

func TestReadComposeMerlin(t *testing.T) {
	cd, notes := composeFixture(t)
	db, ok := cd.Services["db"]
	if !ok || db.Image != "postgres:16" || db.Env["POSTGRES_PASSWORD"] != "${gen.db_postgres_password}" || db.Env["POSTGRES_DB"] != "merlin_cs" {
		t.Fatalf("db %+v", db)
	}
	if !slices.Equal(db.Ready, []string{"pg_isready", "-U", "postgres"}) || db.Data != "/var/lib/postgresql/data" || !slices.Equal(db.Forward, []string{"5434:5432"}) {
		t.Fatalf("db %+v", db)
	}
	if !slices.Contains(cd.Generated, "db_postgres_password") || cd.Published[5434] != (ServicePort{Service: "db", Port: 5432}) {
		t.Fatalf("%+v", cd)
	}
	if _, ok := cd.Services["app"]; ok {
		t.Fatal("service without image drafted")
	}
	for _, sub := range []string{"ports", "./init", "app"} {
		if !noteHas(notes, sub) {
			t.Errorf("no note about %s: %+v", sub, notes)
		}
	}
}

func TestSuggestEnvMerlin(t *testing.T) {
	cd, _ := composeFixture(t)
	ex, _ := os.ReadFile("testdata/compose/.env.example")
	app, gen, notes := SuggestEnv(".env.example", ex, cd)
	if app["DATABASE_URL"] != "postgresql://merlin_cs_owner:${gen.database_url}@db:5432/merlin_cs" ||
		app["DATABASE_URL_WATCHER"] != "postgresql://merlin_cs_watcher:${gen.database_url_watcher}@db:5432/merlin_cs" {
		t.Fatalf("app_env %v", app)
	}
	if !slices.Contains(gen, "database_url") {
		t.Fatalf("gen %v", gen)
	}
	if _, ok := app["LEGACY_DATABASE_URL"]; ok {
		t.Fatal("unpublished port rewritten")
	}
	for _, k := range []string{"LEGACY_DATABASE_URL", "FACEIT_API_KEY"} {
		if !noteHas(notes, k) {
			t.Errorf("no note for %s", k)
		}
	}
	for _, v := range app {
		if strings.Contains(v, "CHANGE_ME") {
			t.Fatal(v)
		}
	}
	for _, n := range notes {
		if strings.Contains(n.Text, "CHANGE_ME") {
			t.Fatal(n.Text)
		}
	}
}

func TestBuildDevEnvValidates(t *testing.T) {
	cd, _ := composeFixture(t)
	ex, _ := os.ReadFile("testdata/compose/.env.example")
	app, gen, _ := SuggestEnv(".env.example", ex, cd)
	in := pipeline(t)
	in.Compose, in.AppEnv, in.Generated, in.EnvFile = cd, app, gen, ".env.example"
	d, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(d.Team), "# from docker-compose.yml: db") || !strings.Contains(string(d.Team), "# from .env.example: DATABASE_URL") {
		t.Fatalf("no source comments:\n%s", d.Team)
	}
	fsys := draftFS(d)
	fsys["harness/tools/tools-mcp"] = &fstest.MapFile{Data: []byte("#!/bin/sh\n"), Mode: 0o755}
	_, vs, err := policy.Resolve(fsys)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if strings.HasPrefix(v.Path, "services") || strings.HasPrefix(v.Path, "app_env") || strings.HasPrefix(v.Path, "generated") {
			t.Errorf("violation %v", v)
		}
	}
}
