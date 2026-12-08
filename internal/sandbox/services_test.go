package sandbox

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func servicesIn() Inputs {
	in := minimalIn
	in.Components = []Component{
		{Service: "agent", Egress: []spec.Dest{{Host: "api.anthropic.com", Port: 443}}},
		{Service: "exec", Egress: []spec.Dest{{Host: "api.anthropic.com", Port: 443}, {Host: "host.docker.internal", Port: 5433, TCP: true}, {Host: "open.faceit.com", Port: 443}}},
	}
	in.Services = []ServiceSpec{{Name: "db", Image: "postgres:16@sha256:" + strings.Repeat("a", 64),
		Ready: []string{"pg_isready", "-U", "postgres"}, Data: "/var/lib/postgresql/data"}}
	in.EnvFiles, in.Exec = true, true
	in.Forwards = []string{"5434=db:5432"}
	in.Volumes = []string{"node_modules"}
	return in
}

type devDoc struct {
	Services map[string]map[string]any `yaml:"services"`
	Volumes  map[string]map[string]any `yaml:"volumes"`
	Networks map[string]map[string]any `yaml:"networks"`
}

func composeOf(t *testing.T, in Inputs) devDoc {
	t.Helper()
	b, err := Compose(in)
	if err != nil {
		t.Fatal(err)
	}
	var d devDoc
	if err := yaml.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func mapKeys(m any) []string {
	var out []string
	for k := range m.(map[string]any) {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestComposeServicesGolden(t *testing.T) {
	b, err := Compose(servicesIn())
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "compose-services.golden.yaml", b)
}

func TestComposeServiceHardening(t *testing.T) {
	d := composeOf(t, servicesIn())
	db := d.Services["db"]
	if db == nil {
		t.Fatal("no db service")
	}
	if _, ok := db["ports"]; ok {
		t.Error("db publishes ports")
	}
	for _, v := range db["volumes"].([]any) {
		if v.(map[string]any)["type"] != "volume" {
			t.Errorf("db mounts %v", v)
		}
	}
	var caps []string
	for _, c := range db["cap_add"].([]any) {
		caps = append(caps, c.(string))
	}
	if !slices.Equal(caps, []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"}) {
		t.Errorf("cap_add %v", caps)
	}
	if got := mapKeys(db["networks"]); !slices.Equal(got, []string{"svc-db"}) {
		t.Errorf("db networks %v", got)
	}
	if d.Networks["svc-db"]["internal"] != true {
		t.Error("svc-db is not internal")
	}
	if d.Volumes["svc-db"]["name"] != "hac-app-12345678-svc-db" {
		t.Errorf("volume %v", d.Volumes["svc-db"])
	}
	for _, s := range []string{"agent", "exec"} {
		if !slices.Contains(mapKeys(d.Services[s]["networks"]), "svc-db") {
			t.Errorf("%s not on svc-db", s)
		}
	}
	env := d.Services["agent"]["environment"].(map[string]any)
	if !strings.Contains(env["NO_PROXY"].(string), "db") || env["HAC_FORWARDS"] != "5434=db:5432" {
		t.Errorf("agent env %v", env)
	}
}

func TestComposeNoValues(t *testing.T) {
	b, _ := Compose(servicesIn())
	for _, s := range []string{"/state/env/agent.env", "/state/env/exec.env", "/state/env/svc-db.env"} {
		if !bytes.Contains(b, []byte(s)) {
			t.Errorf("no env_file %s", s)
		}
	}
	if bytes.Contains(b, []byte("POSTGRES_PASSWORD")) || bytes.Contains(b, []byte("DATABASE_URL")) {
		t.Error("compose names dev env values")
	}
}

func TestComposeExecHostGateway(t *testing.T) {
	d := composeOf(t, servicesIn())
	for _, s := range []string{"egress-exec", "tcp-exec"} {
		if eh, ok := d.Services[s]["extra_hosts"].([]any); !ok || eh[0] != "host.docker.internal:host-gateway" {
			t.Errorf("%s extra_hosts %v", s, d.Services[s]["extra_hosts"])
		}
	}
	if _, ok := d.Services["egress-agent"]["extra_hosts"]; ok {
		t.Error("agent egress reaches the host")
	}
	ex := d.Services["exec"]
	if ex["profiles"].([]any)[0] != "exec" || ex["user"] != "agent" {
		t.Errorf("exec %v", ex)
	}
	if ep := ex["entrypoint"].([]any); ep[1] != "secret-exec" {
		t.Errorf("entrypoint %v", ep)
	}
	for _, n := range mapKeys(ex["networks"]) {
		if n == "agent-egress" || strings.HasPrefix(n, "link-") {
			t.Errorf("exec on %s", n)
		}
	}
	in := servicesIn()
	in.Components[1].Egress = in.Components[1].Egress[2:]
	if _, ok := composeOf(t, in).Services["egress-exec"]["extra_hosts"]; ok {
		t.Error("extra_hosts without host.docker.internal")
	}
}

func TestComponentsExecOnlyWithSecrets(t *testing.T) {
	r := resolved(t, compTeam, "")
	cs, _ := Components(r)
	if cs[len(cs)-1].Service == "exec" {
		t.Fatal("exec component without exec.secrets")
	}
	r.Effective.Exec = spec.Exec{Secrets: []string{"K"}, Network: []string{"open.faceit.com"}}
	cs, err := Components(r)
	if err != nil {
		t.Fatal(err)
	}
	last := cs[len(cs)-1]
	if last.Service != "exec" || !slices.ContainsFunc(last.Egress, func(d spec.Dest) bool { return d.Host == "open.faceit.com" }) ||
		!slices.ContainsFunc(last.Egress, func(d spec.Dest) bool { return d.Host == "api.anthropic.com" }) || len(last.Registries) != 0 {
		t.Fatalf("%+v", last)
	}
}
