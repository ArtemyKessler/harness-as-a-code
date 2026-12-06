package sandbox

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
	"github.com/ArtemyKessler/harness-as-a-code/internal/version"
)

func harnessIn() Inputs {
	in := fullIn
	in.LockHash, in.LocalHash = "sha256:aaaa", "sha256:bbbb"
	in.AgentVersions = map[string]string{"claude-code": "2.1.0", "codex": "0.80.0"}
	return in
}

type svcDoc struct {
	Image       string            `yaml:"image"`
	User        string            `yaml:"user"`
	Command     []string          `yaml:"command"`
	ReadOnly    bool              `yaml:"read_only"`
	Networks    map[string]any    `yaml:"networks"`
	Environment map[string]string `yaml:"environment"`
	Volumes     []struct {
		Type, Source, Target string
		ReadOnly             bool `yaml:"read_only"`
	} `yaml:"volumes"`
}

func services(t *testing.T, in Inputs) map[string]svcDoc {
	t.Helper()
	b, err := Compose(in)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Services map[string]svcDoc `yaml:"services"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Services
}

func TestComposeHarnessService(t *testing.T) {
	s, ok := services(t, harnessIn())[HarnessService]
	if !ok {
		t.Fatal("no mcp-harness")
	}
	if len(s.Networks) != 1 || s.Networks["link-harness"] == nil {
		t.Errorf("networks %v", s.Networks)
	}
	if s.Image != version.RuntimeImage || s.User != "1000:1001" || !s.ReadOnly || s.Command[1] != "harness-server" {
		t.Errorf("%+v", s)
	}
	vols := map[string]bool{}
	src := map[string]string{}
	for _, v := range s.Volumes {
		vols[v.Target], src[v.Target] = v.ReadOnly, v.Source
	}
	if ro, ok := vols["/requests"]; !ok || ro || src["/requests"] != "/wt/.hac/requests" {
		t.Errorf("/requests %v %v", ok, ro)
	}
	if ro, ok := vols["/logs"]; !ok || ro || src["/logs"] != "/wt/.hac/logs" {
		t.Errorf("/logs %v %v", ok, ro)
	}
	if ro, ok := vols["/workspace"]; !ok || !ro {
		t.Error("workspace must be read-only for mcp-harness")
	}
	for k, want := range map[string]string{"HAC_PROJECT": "hac-app-12345678", "HAC_LOCK_HASH": "sha256:aaaa", "HAC_LOCAL_HASH": "sha256:bbbb"} {
		if s.Environment[k] != want {
			t.Errorf("%s=%q", k, s.Environment[k])
		}
	}
}

func TestComposeAgentHarnessWiring(t *testing.T) {
	a := services(t, harnessIn())["agent"]
	if a.Networks["link-harness"] == nil {
		t.Error("agent not on link-harness")
	}
	e := a.Environment
	if !strings.Contains(e["NO_PROXY"], "mcp-harness") || e["HAC_AUDIT_URL"] != "http://mcp-harness:8080/audit" ||
		e["HAC_LOCK_HASH"] != "sha256:aaaa" || e["HAC_LOCAL_HASH"] != "sha256:bbbb" ||
		e["HAC_AGENTS"] != "claude-code@2.1.0,codex@0.80.0" {
		t.Errorf("%v", e)
	}
	for svc, s := range services(t, harnessIn()) {
		if svc != "agent" && svc != HarnessService && s.Networks["link-harness"] != nil {
			t.Errorf("%s is on link-harness", svc)
		}
	}
}

func envoys(ss map[string]svcDoc) []string {
	var out []string
	for n := range ss {
		if strings.HasPrefix(n, "egress-") || strings.HasPrefix(n, "tcp-") || n == SSHRelayService {
			out = append(out, n)
		}
	}
	return out
}

func TestComposeEnvoyAsHostUser(t *testing.T) {
	ss := services(t, harnessIn())
	names := envoys(ss)
	if len(names) < 5 {
		t.Fatalf("envoys %v", names)
	}
	for _, n := range names {
		if ss[n].User != "1000:1001" {
			t.Errorf("%s runs as %q", n, ss[n].User)
		}
	}
}

func TestComposeEnvoyLogsMount(t *testing.T) {
	ss := services(t, harnessIn())
	for _, n := range envoys(ss) {
		ok := false
		for _, v := range ss[n].Volumes {
			if v.Target == "/var/log/hac" && v.Source == "/wt/.hac/logs/proxy" && !v.ReadOnly {
				ok = true
			}
		}
		if !ok {
			t.Errorf("%s has no writable /var/log/hac", n)
		}
	}
}

func TestEnvoyDenyHintsRequestChange(t *testing.T) {
	c := Component{Service: "agent", Egress: []spec.Dest{{Host: "api.anthropic.com", Port: 443}, {Host: "git.internal", Port: 22, TCP: true}}}
	b := string(Envoy(c))
	for _, want := range []string{"request_change", "/var/log/hac/egress-agent.jsonl", "%START_TIME%"} {
		if !strings.Contains(b, want) {
			t.Errorf("egress envoy lacks %q", want)
		}
	}
	if !strings.Contains(string(EnvoyRelay(c)), "/var/log/hac/tcp-agent.jsonl") {
		t.Error("tcp relay log file")
	}
	if !strings.Contains(string(SSHRelay()), "/var/log/hac/ssh-relay.jsonl") {
		t.Error("ssh relay log file")
	}
}
