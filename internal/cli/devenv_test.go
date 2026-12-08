package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var genValue = regexp.MustCompile(`^[A-Za-z0-9]{32}$`)

func TestEnsureGeneratedStable(t *testing.T) {
	dir := t.TempDir()
	a, err := ensureGenerated(dir, []string{"pg_admin", "owner"}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ensureGenerated(dir, []string{"pg_admin", "owner"}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"pg_admin", "owner"} {
		if a[n] != b[n] || !genValue.MatchString(a[n]) {
			t.Fatalf("%s: %q %q", n, a[n], b[n])
		}
		fi, err := os.Stat(filepath.Join(dir, GeneratedDir, n))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %v %v", n, fi.Mode(), err)
		}
	}
	if a["pg_admin"] == a["owner"] {
		t.Fatal("values repeat")
	}
}

func TestEnsureGeneratedAddsOnly(t *testing.T) {
	dir := t.TempDir()
	first, _ := ensureGenerated(dir, []string{"a"}, rand.Reader)
	second, err := ensureGenerated(dir, []string{"a", "b"}, rand.Reader)
	if err != nil || second["a"] != first["a"] || !genValue.MatchString(second["b"]) {
		t.Fatalf("%v %v", second, err)
	}
	if _, err := ensureGenerated(dir, []string{"b"}, rand.Reader); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, GeneratedDir, "a")); err != nil {
		t.Fatal("removed name deleted:", err)
	}
}

func TestEnvFileQuoting(t *testing.T) {
	b, err := envFile(map[string]string{"X": "a$HOME b", "A": "1"})
	if err != nil || string(b) != "A='1'\nX='a$HOME b'\n" {
		t.Fatalf("%q %v", b, err)
	}
	for _, v := range []string{"it's", "a\nb", "a\rb"} {
		_, err := envFile(map[string]string{"Y": v})
		if err == nil || !strings.Contains(err.Error(), "Y") || strings.Contains(err.Error(), v) {
			t.Fatalf("%q: %v", v, err)
		}
	}
}

func devEnvHarness() spec.Harness {
	return spec.Harness{
		Services:  map[string]spec.Service{"db": {Image: "postgres:16", Env: map[string]string{"POSTGRES_PASSWORD": "${gen.pg_admin}"}}},
		Generated: []string{"pg_admin", "owner"},
		AppEnv:    map[string]string{"DATABASE_URL": "postgresql://merlin_cs_owner:${gen.owner}@db:5432/merlin_cs"},
		AgentEnv:  []string{"OPENAI_API_KEY"},
		Secrets:   map[string]spec.SecretSource{"OPENAI_API_KEY": {Env: "OPENAI_API_KEY"}},
	}
}

func TestWriteDevEnvAgentEnvMissing(t *testing.T) {
	d := Deps{Getenv: func(string) string { return "" }, Rand: rand.Reader}
	p := sandboxPaths{state: t.TempDir()}
	e := devEnvHarness()
	e.Secrets = nil
	var out bytes.Buffer
	err := writeDevEnv(context.Background(), p, d, e, &out)
	var ee exitError
	if !errors.As(err, &ee) || !strings.Contains(out.String(), "secrets.missing") || !strings.Contains(out.String(), "OPENAI_API_KEY") {
		t.Fatalf("%v %q", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(p.state, EnvDir)); err == nil {
		t.Fatal("env files written")
	}
}

func TestWriteDevEnvContent(t *testing.T) {
	d := Deps{Getenv: func(k string) string {
		if k == "OPENAI_API_KEY" {
			return "k1"
		}
		return ""
	}, Rand: rand.Reader}
	p := sandboxPaths{state: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(p.state, EnvDir), 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(p.state, EnvDir, "svc-old.env")
	os.WriteFile(stale, []byte("X='1'\n"), 0o600)
	if err := writeDevEnv(context.Background(), p, d, devEnvHarness(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	read := func(n string) string {
		b, err := os.ReadFile(filepath.Join(p.state, EnvDir, n))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	owner, _ := os.ReadFile(filepath.Join(p.state, GeneratedDir, "owner"))
	pg, _ := os.ReadFile(filepath.Join(p.state, GeneratedDir, "pg_admin"))
	agent := read("agent.env")
	if !strings.Contains(agent, "DATABASE_URL='postgresql://merlin_cs_owner:"+string(owner)+"@db:5432/merlin_cs'\n") || !strings.Contains(agent, "OPENAI_API_KEY='k1'\n") {
		t.Fatalf("agent.env %q", agent)
	}
	if read("exec.env") != agent {
		t.Fatal("exec.env differs")
	}
	if read("svc-db.env") != "POSTGRES_PASSWORD='"+string(pg)+"'\n" {
		t.Fatalf("svc-db.env %q", read("svc-db.env"))
	}
	if _, err := os.Stat(stale); err == nil {
		t.Fatal("stale service env file kept")
	}
}
