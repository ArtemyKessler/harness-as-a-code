package sandbox

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestComponentsAuthHosts(t *testing.T) {
	cs, err := Components(resolved(t, `version: 1
agents: { claude-code: { version: "2.x" }, codex: { version: "0.x" } }
network: { egress: [api.anthropic.com] }
mcp:
  empty: { image: "ghcr.io/x/z:1", network: [] }
`, ""))
	if err != nil {
		t.Fatal(err)
	}
	want := []spec.Dest{{Host: "api.anthropic.com", Port: 443}, {Host: "auth.openai.com", Port: 443}, {Host: "chatgpt.com", Port: 443},
		{Host: "claude.ai", Port: 443}, {Host: "platform.claude.com", Port: 443}}
	if !reflect.DeepEqual(cs[0].Egress, want) {
		t.Fatalf("agent egress = %+v", cs[0].Egress)
	}
	if len(cs[1].Egress) != 0 {
		t.Fatalf("mcp egress = %+v", cs[1].Egress)
	}
}

type authDoc struct {
	Services map[string]struct {
		Volumes []struct {
			Type, Source, Target string
			ReadOnly             bool `yaml:"read_only"`
		} `yaml:"volumes"`
		Environment map[string]string `yaml:"environment"`
	} `yaml:"services"`
	Volumes map[string]struct {
		Name     string `yaml:"name"`
		External bool   `yaml:"external"`
	} `yaml:"volumes"`
}

func authInputs(claude, codex spec.AuthChoice) Inputs {
	in := fullIn
	in.Auth = map[string]spec.AuthChoice{"claude-code": claude, "codex": codex}
	return in
}

func TestComposeAuthOnlyAgent(t *testing.T) {
	b, err := Compose(authInputs(spec.AuthChoice{Method: "subscription", Profile: "default"}, spec.AuthChoice{Method: "api_key", Secret: "OPENAI_KEY"}))
	if err != nil {
		t.Fatal(err)
	}
	var doc authDoc
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	for svc, s := range doc.Services {
		for _, v := range s.Volumes {
			isAuth := strings.HasPrefix(v.Target, "/var/lib/hac/auth") || strings.HasPrefix(v.Target, "/run/hac/auth")
			if isAuth && svc != "agent" {
				t.Errorf("%s mounts %s", svc, v.Target)
			}
		}
		for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"} {
			if _, ok := s.Environment[k]; ok {
				t.Errorf("%s has %s", svc, k)
			}
		}
	}
	agent := doc.Services["agent"]
	if agent.Environment["HAC_AUTH"] != "claude-code=subscription:default,codex=api_key" {
		t.Fatalf("HAC_AUTH = %q", agent.Environment["HAC_AUTH"])
	}
	var vol, key bool
	for _, v := range agent.Volumes {
		if v.Target == "/var/lib/hac/auth/claude-code" && v.Type == "volume" {
			vol = true
		}
		if v.Target == "/run/hac/auth/codex" && v.Source == "/state/auth/codex" && v.ReadOnly {
			key = true
		}
		if v.Target == "/var/lib/hac/auth/codex" {
			t.Error("codex api_key must not mount a login volume")
		}
	}
	if !vol || !key {
		t.Fatalf("volumes = %+v", agent.Volumes)
	}
	if bytes.Contains(b, []byte("OPENAI_KEY")) {
		t.Fatal("secret name leaked into compose")
	}
}

func TestComposeAuthProfiles(t *testing.T) {
	names := map[string]bool{}
	for _, p := range []string{"work", "default"} {
		b, _ := Compose(authInputs(spec.AuthChoice{Method: "subscription", Profile: p}, spec.AuthChoice{Method: "subscription", Profile: "default"}))
		var doc authDoc
		yaml.Unmarshal(b, &doc)
		v := doc.Volumes["auth-claude-code"]
		if !v.External {
			t.Fatalf("not external: %+v", doc.Volumes)
		}
		names[v.Name] = true
	}
	if !names["hac-auth-claude-code-work"] || !names["hac-auth-claude-code-default"] {
		t.Fatalf("names = %v", names)
	}
}

func TestDockerfileCredLinks(t *testing.T) {
	d := string(AgentDockerfile(agentImg))
	for _, w := range []string{
		"ln -s /var/lib/hac/auth/claude-code/.credentials.json /home/agent/.claude/.credentials.json",
		"ln -s /var/lib/hac/auth/codex/auth.json /home/agent/.codex/auth.json",
		"mkdir -p /var/lib/hac/auth/claude-code /var/lib/hac/auth/codex",
	} {
		if !strings.Contains(d, w) {
			t.Errorf("no %q in\n%s", w, d)
		}
	}
}
