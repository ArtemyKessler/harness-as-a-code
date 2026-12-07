package sandbox

import (
	"bytes"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

var minimalIn = Inputs{
	Project: "hac-app-12345678", Root: "/repo", StateDir: "/state", RenderDir: "/repo/.hac/render",
	Components: []Component{{Service: "agent", Egress: []spec.Dest{{Host: "api.anthropic.com", Port: 443}}}},
	AgentImage: "hac-agent-hac-app-12345678:0123456789ab",
	Git:        GitLayout{DotGit: "/repo/.git", GitDir: "/repo/.git", CommonDir: "/repo/.git"},
	Agents:     []string{"claude-code"},
	GitName:    "Dev", GitEmail: "dev@example.com",
}

var fullIn = Inputs{
	Project: "hac-app-12345678", Root: "/wt", StateDir: "/state", RenderDir: "/wt/.hac/render",
	Components: []Component{
		{Service: "agent", Egress: []spec.Dest{{Host: "api.anthropic.com", Port: 443}, {Host: "git.internal", Port: 2222, TCP: true}}, Registries: []string{"registry.npmjs.org"}},
		{Service: "mcp-db", Egress: []spec.Dest{{Host: "db.internal", Port: 5432, TCP: true}}},
		{Service: "mcp-github", Egress: []spec.Dest{{Host: "api.github.com", Port: 443}}},
		{Service: "mcp-pkg", Egress: []spec.Dest{{Host: "api.example.com", Port: 443}}},
		{Service: "mcp-remote", Egress: []spec.Dest{{Host: "mcp.example.com", Port: 443}}},
	},
	AgentImage: "hac-agent-hac-app-12345678:0123456789ab",
	MCPs: []MCPService{
		{Name: "db", Image: "hac-mcp-hac-app-12345678-db:aaaaaaaaaaaa", Workspace: "ro", Command: true, HostFiles: []string{"harness/tools"}},
		{Name: "github", Image: "hac-mcp-hac-app-12345678-github:bbbbbbbbbbbb", Secrets: []string{"GITHUB_TOKEN"}},
		{Name: "pkg", Image: "hac-mcp-hac-app-12345678-pkg:cccccccccccc", Env: map[string]string{"MODE": "ro"}},
		{Name: "remote", Image: "hac-mcp-hac-app-12345678-remote:dddddddddddd", Secrets: []string{"REMOTE_TOKEN"}},
	},
	HostFiles: []string{"harness/hooks/check.sh"},
	Git: GitLayout{DotGit: "/wt/.git", GitDir: "/repo/.git/worktrees/wt", CommonDir: "/repo/.git", Worktree: true, WorktreeConfig: true,
		InGitDir: "/repo/.git/worktrees/wt", InCommonDir: "/repo/.git"},
	Volumes: []string{"node_modules", "~/.cache"},
	Agents:  []string{"claude-code", "codex"},
	GitName: "Dev", GitEmail: "dev@example.com",
	Registries: true, UID: 1000, GID: 1001,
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
		User        string            `yaml:"user"`
		Ports       []string          `yaml:"ports"`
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
		if has(nets(svc), "outside") && !strings.HasPrefix(svc, "egress-") && svc != SSHRelayService {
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
	for _, p := range []string{"/host-repo", "/etc/hac/repo/harness/hooks/check.sh", "/etc/claude-code", "/etc/codex"} {
		if v, ok := ro[p]; !ok || !v {
			t.Errorf("%s must be mounted read-only in agent (mounted=%v)", p, ok)
		}
	}
	if v, ok := ro["/workspace"]; !ok || v {
		t.Error("the clone volume must be writable")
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

// MCP secrets are host files readable only by the host user, so every MCP runs as that user.
func TestComposeMCPsRunAsHostUser(t *testing.T) {
	b, _ := Compose(fullIn)
	var doc composeDoc
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	for _, svc := range []string{"mcp-db", "mcp-github"} {
		if u := doc.Services[svc].User; u != "1000:1001" {
			t.Errorf("%s runs as %q, want 1000:1001", svc, u)
		}
	}
}

// Docker publishes no ports for a container that is only on internal networks, so SSH reaches
// the agent through a relay that sits on outside and agent-egress.
func TestComposeSSHRelay(t *testing.T) {
	for _, in := range []Inputs{minimalIn, fullIn} {
		b, _ := Compose(in)
		var doc composeDoc
		if err := yaml.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		if p := doc.Services["agent"].Ports; len(p) != 0 {
			t.Errorf("agent publishes %v", p)
		}
		r, ok := doc.Services[SSHRelayService]
		if !ok {
			t.Fatal("no ssh relay")
		}
		if len(r.Ports) != 1 || r.Ports[0] != "127.0.0.1::2222" {
			t.Errorf("relay ports %v", r.Ports)
		}
		if len(r.Networks) != 2 || !hasKey(r.Networks, "outside") || !hasKey(r.Networks, "agent-egress") {
			t.Errorf("relay networks %v", r.Networks)
		}
	}
}

func hasKey(mp map[string]any, k string) bool { _, ok := mp[k]; return ok }

func TestSSHRelayEnvoy(t *testing.T) {
	golden(t, "envoy-ssh-relay.golden.yaml", SSHRelay())
	if !strings.Contains(string(SSHRelay()), "address: agent") {
		t.Error("relay does not point at the agent")
	}
}

func TestComposeAgentVolumesEnv(t *testing.T) {
	b, _ := Compose(fullIn)
	var doc composeDoc
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc.Services["agent"].Environment["HAC_VOLUMES"]; got != "/workspace/node_modules:/home/agent/.cache" {
		t.Fatalf("HAC_VOLUMES %q", got)
	}
}

type mountsOf map[string]struct {
	Source string
	RO     bool
}

func agentMounts(t *testing.T, in Inputs) mountsOf {
	t.Helper()
	b, _ := Compose(in)
	var doc composeDoc
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	out := mountsOf{}
	for _, v := range doc.Services["agent"].Volumes {
		out[v.Target] = struct {
			Source string
			RO     bool
		}{v.Source, v.ReadOnly}
	}
	return out
}

func TestComposeGitConfigEnv(t *testing.T) {
	for _, c := range []struct {
		in   Inputs
		want []string
	}{
		{minimalIn, []string{"1", "core.hooksPath", incontainer.GitHooksDir}},
		{fullIn, []string{"1", "core.hooksPath", incontainer.GitHooksDir}},
	} {
		b, _ := Compose(c.in)
		var doc composeDoc
		yaml.Unmarshal(b, &doc)
		env := doc.Services["agent"].Environment
		got := []string{env["GIT_CONFIG_COUNT"], env["GIT_CONFIG_KEY_0"], env["GIT_CONFIG_VALUE_0"]}
		if len(c.want) == 5 {
			got = append(got, env["GIT_CONFIG_KEY_1"], env["GIT_CONFIG_VALUE_1"])
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("got %v want %v", got, c.want)
		}
	}
}

type volDoc struct {
	Type, Source, Target string
	ReadOnly             bool `yaml:"read_only"`
}

func serviceVolumes(t *testing.T, in Inputs) (map[string][]volDoc, map[string]any) {
	t.Helper()
	b, _ := Compose(in)
	var doc struct {
		Services map[string]struct {
			Volumes []volDoc `yaml:"volumes"`
		} `yaml:"services"`
		Volumes map[string]any `yaml:"volumes"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string][]volDoc{}
	for k, v := range doc.Services {
		out[k] = v.Volumes
	}
	return out, doc.Volumes
}

// Agent clone design: no container the agent can write to binds the host working copy.
func TestComposeAgentNoHostWorkingCopy(t *testing.T) {
	vols, _ := serviceVolumes(t, fullIn)
	for svc, vs := range vols {
		if svc != "agent" && !strings.HasPrefix(svc, "mcp-") || svc == HarnessService {
			continue
		}
		for _, v := range vs {
			if v.Type == "bind" && (v.Source == fullIn.Root || strings.HasPrefix(v.Target, "/workspace")) {
				t.Errorf("%s binds %s → %s", svc, v.Source, v.Target)
			}
		}
	}
	var clone, host bool
	for _, v := range vols["agent"] {
		clone = clone || (v.Type == "volume" && v.Source == "workspace" && v.Target == "/workspace" && !v.ReadOnly)
		host = host || (v.Type == "bind" && v.Source == "/repo/.git" && v.Target == "/host-repo" && v.ReadOnly)
	}
	if !clone || !host {
		t.Fatalf("clone volume %v, host repo %v: %+v", clone, host, vols["agent"])
	}
	for _, v := range vols["mcp-db"] {
		if v.Target == "/workspace" && (v.Type != "volume" || v.Source != "workspace" || !v.ReadOnly) {
			t.Errorf("mcp-db workspace %+v", v)
		}
	}
}

func TestComposeCommandMCPUsesHostRepo(t *testing.T) {
	vols, _ := serviceVolumes(t, fullIn)
	found := false
	for _, v := range vols["mcp-db"] {
		if v.Source == "/wt/harness/tools" && v.Target == "/etc/hac/repo/harness/tools" && v.ReadOnly {
			found = true
		}
	}
	if !found {
		t.Fatalf("%+v", vols["mcp-db"])
	}
}

func TestComposeHookFilesMounted(t *testing.T) {
	vols, _ := serviceVolumes(t, fullIn)
	for _, v := range vols["agent"] {
		if v.Target == "/etc/hac/repo/harness/hooks/check.sh" && v.Source == "/wt/harness/hooks/check.sh" && v.ReadOnly {
			return
		}
	}
	t.Fatalf("%+v", vols["agent"])
}

func TestComposeHarnessServiceReadsHost(t *testing.T) {
	vols, _ := serviceVolumes(t, fullIn)
	for _, v := range vols[HarnessService] {
		if v.Target == "/workspace" && v.Source == "/wt" && v.ReadOnly && v.Type == "bind" {
			return
		}
	}
	t.Fatalf("%+v", vols[HarnessService])
}

func TestComposeWorkspaceVolumeName(t *testing.T) {
	_, top := serviceVolumes(t, minimalIn)
	if w, _ := top["workspace"].(map[string]any); w["name"] != "hac-app-12345678-workspace" {
		t.Fatalf("%v", top)
	}
}

// A literal $ in an MCP env value reaches the container as is: compose must not fill it from the host env.
func TestComposeEscapesEnvDollar(t *testing.T) {
	in := fullIn
	in.MCPs = append([]MCPService(nil), fullIn.MCPs...)
	for i := range in.MCPs {
		if in.MCPs[i].Name == "pkg" {
			in.MCPs[i].Env = map[string]string{"GH": "${GITHUB_TOKEN}"}
		}
	}
	b, err := Compose(in)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte("$${GITHUB_TOKEN}")) {
		t.Fatalf("env value not escaped:\n%s", b)
	}
}
