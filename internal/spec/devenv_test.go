package spec

import (
	"slices"
	"testing"
	"testing/fstest"
)

const devEnvExample = `version: 1
services:
  db:
    image: postgres:16
    env:
      POSTGRES_USER: postgres
      POSTGRES_PASSWORD: ${gen.pg_admin}
      POSTGRES_DB: merlin_cs
    ready: [pg_isready, -U, postgres]
    data: /var/lib/postgresql/data
    forward: ["5434:5432"]
generated: [pg_admin, owner, api, watcher]
app_env:
  DATABASE_URL: postgresql://merlin_cs_owner:${gen.owner}@db:5432/merlin_cs
agent_env: [OPENAI_API_KEY]
exec:
  secrets: [LEGACY_DATABASE_URL, FACEIT_API_KEY]
  network: [host.docker.internal:5433, open.faceit.com]
`

func TestDevEnvParse(t *testing.T) {
	lr, err := Load(fstest.MapFS{"harness.yaml": {Data: []byte(devEnvExample)}}, "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	h := lr.Harness
	if !slices.Equal(h.Services["db"].Forward, []string{"5434:5432"}) || h.Services["db"].Data != "/var/lib/postgresql/data" {
		t.Fatalf("services: %+v", h.Services)
	}
	if !slices.Equal(h.Exec.Secrets, []string{"LEGACY_DATABASE_URL", "FACEIT_API_KEY"}) || len(h.Exec.Network) != 2 {
		t.Fatalf("exec: %+v", h.Exec)
	}
	if len(h.Generated) != 4 || h.AppEnv["DATABASE_URL"] == "" || !slices.Equal(h.AgentEnv, []string{"OPENAI_API_KEY"}) {
		t.Fatalf("env: %+v %+v %+v", h.Generated, h.AppEnv, h.AgentEnv)
	}
}

func TestDevEnvTeamOnly(t *testing.T) {
	for field, y := range map[string]string{
		"services":  "services: {db: {image: x}}\n",
		"generated": "generated: [a]\n",
		"app_env":   "app_env: {A: b}\n",
		"agent_env": "agent_env: [A]\n",
		"exec":      "exec: {secrets: [A]}\n",
	} {
		fs := fstest.MapFS{"harness.yaml": {Data: []byte("version: 1\n")}, "harness.local.yaml": {Data: []byte("version: 1\n" + y)}}
		team, _ := Load(fs, "harness.yaml")
		local, err := Load(fs, "harness.local.yaml")
		if err != nil {
			t.Fatal(err)
		}
		_, vs := Merge(team, local)
		found := false
		for _, v := range vs {
			if v.Rule == "local.field" && v.Path == field {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: %v", field, vs)
		}
	}
}

func TestExpandGen(t *testing.T) {
	got := ExpandGen("postgresql://u:${gen.owner}@db:5432/x", map[string]string{"owner": "abc"})
	if got != "postgresql://u:abc@db:5432/x" {
		t.Fatal(got)
	}
}

func TestParseForward(t *testing.T) {
	f, err := ParseForward("5434:5432")
	if err != nil || f.Local != 5434 || f.Port != 5432 {
		t.Fatal(f, err)
	}
	for _, bad := range []string{"5434", "0:1", "a:1", "1:70000"} {
		if _, err := ParseForward(bad); err == nil {
			t.Error(bad)
		}
	}
}
