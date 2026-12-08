package plan

import (
	"bytes"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

const devEnvHarness = `version: 1
services:
  db:
    image: postgres:16
    env: {POSTGRES_PASSWORD: "${gen.pg_admin}"}
    data: /var/lib/postgresql/data
generated: [pg_admin, owner]
app_env:
  DATABASE_URL: postgresql://merlin_cs_owner:${gen.owner}@db:5432/merlin_cs
agent_env: [OPENAI_API_KEY]
exec:
  secrets: [FACEIT_API_KEY]
  network: [open.faceit.com]
`

func devSnap(t *testing.T, y string) Snapshot {
	t.Helper()
	fsys := fstest.MapFS{"harness.yaml": {Data: []byte(y)}}
	lr, err := spec.Load(fsys, "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r, vs := spec.Merge(lr, nil)
	if len(vs) > 0 {
		t.Fatal(vs)
	}
	return Build(r, nil, nil, fsys, nil)
}

func TestSnapshotDevEnv(t *testing.T) {
	m := flatten(devSnap(t, devEnvHarness))
	for _, k := range []string{"service:db", "service-data:db", "generated:pg_admin", "generated:owner", "app-env:DATABASE_URL",
		"agent-env:OPENAI_API_KEY", "exec-secret:FACEIT_API_KEY", "egress:exec:open.faceit.com"} {
		if _, ok := m[k]; !ok {
			t.Errorf("no %s in %v", k, m)
		}
	}
	if !strings.Contains(m["app-env:DATABASE_URL"], "${gen.owner}") || m["service:db"] != "postgres:16" {
		t.Errorf("values: %q %q", m["app-env:DATABASE_URL"], m["service:db"])
	}
}

func TestPlanAgentEnvWarning(t *testing.T) {
	var b bytes.Buffer
	s := devSnap(t, devEnvHarness)
	FormatText(&b, Diff(Snapshot{}, s), s)
	for _, want := range []string{"warning: agent_env: OPENAI_API_KEY are real secrets visible to the agent: dev accounts only, revocable",
		"note: exec.secrets FACEIT_API_KEY reach only hac exec --secrets, never the agent"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in\n%s", want, b.String())
		}
	}
}

func TestDiffAgentEnvAdded(t *testing.T) {
	old := devSnap(t, strings.Replace(devEnvHarness, "agent_env: [OPENAI_API_KEY]\n", "", 1))
	if find(Diff(old, devSnap(t, devEnvHarness)), "added", "agent-env:OPENAI_API_KEY") == nil {
		t.Fatal("no added agent-env")
	}
}
