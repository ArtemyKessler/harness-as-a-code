package sandbox

import (
	"bytes"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var minimalIn = Inputs{
	Project: "hac-app-12345678", Root: "/repo", StateDir: "/state", RenderDir: "/repo/.hac/render",
	Components: []Component{{Service: "agent", Egress: []spec.Dest{{Host: "api.anthropic.com", Port: 443}}}},
	AgentImage: "hac-agent-hac-app-12345678:0123456789ab",
	Mounts:     []string{".hac", "harness.lock", "harness.yaml"},
	Git:        GitLayout{GitDir: "/repo/.git", CommonDir: "/repo/.git"},
	Agents:     []string{"claude-code"},
	GitName:    "Dev", GitEmail: "dev@example.com",
}

var fullIn = Inputs{
	Project: "hac-app-12345678", Root: "/wt", StateDir: "/state", RenderDir: "/wt/.hac/render",
	Components: []Component{
		{Service: "agent", Egress: []spec.Dest{{Host: "api.anthropic.com", Port: 443}, {Host: "git.internal", Port: 2222, TCP: true}}, Registries: []string{"registry.npmjs.org"}},
		{Service: "mcp-db", Egress: []spec.Dest{{Host: "db.internal", Port: 5432, TCP: true}}},
		{Service: "mcp-github", Egress: []spec.Dest{{Host: "api.github.com", Port: 443}}},
	},
	AgentImage: "hac-agent-hac-app-12345678:0123456789ab",
	MCPs: []MCPService{
		{Name: "db", Image: "hac-mcp-hac-app-12345678-db:aaaaaaaaaaaa", Workspace: "ro", Command: true},
		{Name: "github", Image: "hac-mcp-hac-app-12345678-github:bbbbbbbbbbbb", Secrets: []string{"GITHUB_TOKEN"}},
	},
	Mounts:     []string{".claude", ".hac", "harness", "harness.lock", "harness.yaml", "sub/AGENTS.md"},
	Git:        GitLayout{GitDir: "/repo/.git/worktrees/wt", CommonDir: "/repo/.git", Worktree: true, WorktreeConfig: true},
	Volumes:    []string{"node_modules", "~/.cache"},
	Agents:     []string{"claude-code", "codex"},
	GitName:    "Dev", GitEmail: "dev@example.com",
	Registries: true,
}

func TestComposeGolden(t *testing.T) {
	for name, in := range map[string]Inputs{"compose-minimal.golden.yaml": minimalIn, "compose-full.golden.yaml": fullIn} {
		b, err := Compose(in)
		if err != nil {
			t.Fatal(err)
		}
		golden(t, name, b)
	}
}

func TestComposeDeterministic(t *testing.T) {
	a, _ := Compose(fullIn)
	b, _ := Compose(fullIn)
	if !bytes.Equal(a, b) {
		t.Fatal("not deterministic")
	}
}

type composeDoc struct {
	Networks map[string]struct {
		Internal bool `yaml:"internal"`
	} `yaml:"networks"`
	Services map[string]struct {
		Networks map[string]any `yaml:"networks"`
		Volumes  []struct {
			Type, Source, Target string
			ReadOnly             bool `yaml:"read_only"`
		} `yaml:"volumes"`
		Environment map[string]string `yaml:"environment"`
	} `yaml:"services"`
}

func TestComposeIsolation(t *testing.T) {
	b, err := Compose(fullIn)
	if err != nil {
		t.Fatal(err)
	}
	var doc composeDoc
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	nets := func(svc string) []string {
		var out []string
		for n := range doc.Services[svc].Networks {
			out = append(out, n)
		}
		return out
	}
	has := func(list []string, s string) bool {
		for _, x := range list {
			if x == s {
				return true
			}
		}
		return false
	}
	for _, n := range nets("agent") {
		if n == "outside" || (strings.HasPrefix(n, "mcp-") && (strings.HasSuffix(n, "-egress") || strings.HasSuffix(n, "-tcp"))) {
			t.Errorf("agent is on %s", n)
		}
	}
	for _, m := range []string{"db", "github"} {
		got := nets("mcp-" + m)
		for _, n := range got {
			if n != "link-"+m && n != "mcp-"+m+"-egress" && n != "mcp-"+m+"-tcp" {
				t.Errorf("mcp-%s is on %s", m, n)
			}
		}
		if !has(got, "link-"+m) || !has(got, "mcp-"+m+"-egress") {
			t.Errorf("mcp-%s networks %v", m, got)
		}
	}
	for svc := range doc.Services {
		if has(nets(svc), "outside") && !strings.HasPrefix(svc, "egress-") {
			t.Errorf("%s is on outside", svc)
		}
		for _, v := range doc.Services[svc].Volumes {
			if strings.Contains(v.Source, "docker.sock") {
				t.Errorf("%s mounts docker.sock", svc)
			}
			if strings.HasSuffix(v.Source, "ca.key") || strings.Contains(v.Source, "/pki/ca.key") {
				t.Errorf("%s mounts the CA key", svc)
			}
			if svc == "agent" && strings.Contains(v.Source, "/secrets") {
				t.Errorf("agent mounts secrets %s", v.Source)
			}
		}
	}
	for n, nw := range doc.Networks {
		if n != "outside" && !nw.Internal {
			t.Errorf("network %s is not internal", n)
		}
	}
	ro := map[string]bool{}
	for _, v := range doc.Services["agent"].Volumes {
		ro[v.Target] = v.ReadOnly
	}
	for _, p := range []string{"/workspace/harness", "/workspace/harness.yaml", "/workspace/sub/AGENTS.md", "/workspace/.claude",
		"/repo/.git/hooks", "/repo/.git/config", "/repo/.git/worktrees/wt/config.worktree", "/etc/claude-code", "/etc/codex"} {
		if v, ok := ro[p]; !ok || !v {
			t.Errorf("%s must be mounted read-only in agent (mounted=%v)", p, ok)
		}
	}
	if ro["/workspace"] || ro["/repo/.git"] {
		t.Error("workspace and git dir must be writable")
	}
}

func TestComposeNoSecretValues(t *testing.T) {
	b, _ := Compose(fullIn)
	if bytes.Contains(b, []byte("${")) {
		t.Fatal("compose must not interpolate variables")
	}
	var doc composeDoc
	yaml.Unmarshal(b, &doc)
	for svc, s := range doc.Services {
		if _, ok := s.Environment["GITHUB_TOKEN"]; ok {
			t.Errorf("%s has the secret in its environment", svc)
		}
	}
}
