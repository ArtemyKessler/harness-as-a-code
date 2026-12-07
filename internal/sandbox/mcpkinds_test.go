package sandbox

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func mustDF(t *testing.T, in MCPImage) string {
	t.Helper()
	b, err := MCPDockerfile(in)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantAll(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in\n%s", w, got)
		}
	}
}

func TestMCPDockerfileNpmLocked(t *testing.T) {
	in := MCPImage{Kind: "package", Runtime: "hac-runtime:dev", From: DefaultBase, Context: "mcp-gh",
		Package: spec.Package{Eco: "npm", Name: "@s/server-gh", Spec: "^1"}, Version: "1.4.2", Locked: true, Args: []string{"--a", "b"}}
	d := mustDF(t, in)
	wantAll(t, d, "FROM "+DefaultBase+"\n", "COPY mcp-gh/ /opt/mcp/\n", "RUN cd /opt/mcp && npm ci --omit=dev --no-audit --no-fund",
		"symlinkSync", `"server-gh"`, `CMD ["node","/opt/mcp/server","--a","b"]`)
	if strings.Contains(d, "npm install") {
		t.Error("locked package installed without the lockfile")
	}
	in.Bin = "gh-mcp"
	wantAll(t, mustDF(t, in), `"gh-mcp"`)
}

func TestMCPDockerfileNpmPersonal(t *testing.T) {
	d := mustDF(t, MCPImage{Kind: "package", Runtime: "r", From: DefaultBase, Package: spec.Package{Eco: "npm", Name: "x", Spec: "1.2.3"}, Version: "1.2.3"})
	wantAll(t, d, "RUN mkdir -p /opt/mcp && cd /opt/mcp && npm install --omit=dev --no-audit --no-fund --ignore-scripts=false x@1.2.3")
	if strings.Contains(d, "COPY mcp-") {
		t.Error("personal package copies a lockfile")
	}
}

func TestMCPDockerfilePypi(t *testing.T) {
	d := mustDF(t, MCPImage{Kind: "package", Runtime: "r", From: UVImage, Context: "mcp-f", Package: spec.Package{Eco: "pypi", Name: "mcp-server-fetch"}, Version: "2025.4.7", Locked: true, Args: []string{"--x"}})
	wantAll(t, d, "FROM "+UVImage+"\n", "COPY mcp-f/requirements.txt /opt/mcp/requirements.txt\n", "uv venv /opt/mcp/venv",
		"uv pip install --python /opt/mcp/venv --require-hashes -r /opt/mcp/requirements.txt",
		`CMD ["/opt/mcp/venv/bin/mcp-server-fetch","--x"]`)
	p := mustDF(t, MCPImage{Kind: "package", Runtime: "r", From: UVImage, Package: spec.Package{Eco: "pypi", Name: "y", Spec: "==1.0"}, Version: "1.0", Bin: "ybin"})
	wantAll(t, p, "uv pip install --python /opt/mcp/venv y==1.0", `CMD ["/opt/mcp/venv/bin/ybin"]`)
}

func TestRelayDockerfile(t *testing.T) {
	d := mustDF(t, MCPImage{Kind: "url", Runtime: "hac-runtime:dev", Upstream: "https://r.test/mcp",
		Headers: map[string]string{"X-Token": "${T}", "Authorization": "Bearer ${A}"}})
	wantAll(t, d, "FROM scratch\n", "FROM "+EnvoyImage+" AS certs\n",
		"COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt\n",
		`ENTRYPOINT ["/hac/hac","mcp-bridge","--listen",":8080","--secrets-dir","/run/hac/secrets","--upstream","https://r.test/mcp","--header","Authorization=Bearer ${A}","--header","X-Token=${T}"]`)
	if strings.Contains(d, "CMD") {
		t.Error("relay has a CMD")
	}
}

func TestMCPDockerfileImageArgs(t *testing.T) {
	d := mustDF(t, MCPImage{Runtime: "r", From: "x@sha256:1", Command: []string{"/srv", "stdio"}, Args: []string{"--ro"}})
	wantAll(t, d, `CMD ["/srv","stdio","--ro"]`)
}

func TestComposeMCPEnv(t *testing.T) {
	in := fullIn
	in.MCPs = slices.Clone(fullIn.MCPs)
	in.MCPs[1].Env = map[string]string{"MODE": "ro"}
	b, err := Compose(in)
	if err != nil {
		t.Fatal(err)
	}
	var doc authDoc
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	env := doc.Services["mcp-github"].Environment
	if env["MODE"] != "ro" || env["HTTPS_PROXY"] == "" {
		t.Fatalf("env %v", env)
	}
}

const oauthTeam = `version: 1
agents: { claude-code: { version: "2.x" } }
network: { egress: [api.anthropic.com] }
mcp:
  linear: { url: "https://mcp.linear.app/mcp", auth: oauth, network: [linear.app] }
  relay: { url: "https://r.test:8443/mcp", auth: header, headers: { A: "${T}" }, secrets: [T], network: [auth.r.test] }
`

func TestComponentsOAuth(t *testing.T) {
	cs, err := Components(resolved(t, oauthTeam, ""))
	if err != nil {
		t.Fatal(err)
	}
	var hosts []string
	for _, d := range cs[0].Egress {
		hosts = append(hosts, d.Host)
	}
	for _, h := range []string{"mcp.linear.app", "linear.app"} {
		if !slices.Contains(hosts, h) {
			t.Errorf("agent egress %v lacks %s", hosts, h)
		}
	}
	for _, c := range cs {
		if c.Service == "mcp-linear" {
			t.Error("oauth MCP got a container")
		}
	}
	if got := OAuthMCPs(resolved(t, oauthTeam, "").Effective); !reflect.DeepEqual(got, []string{"linear"}) {
		t.Errorf("OAuthMCPs = %v", got)
	}
}

func TestComponentsRelay(t *testing.T) {
	cs, err := Components(resolved(t, oauthTeam, ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Service == "mcp-relay" {
			want := []spec.Dest{{Host: "auth.r.test", Port: 443}, {Host: "r.test", Port: 8443, TCP: true}}
			if !reflect.DeepEqual(c.Egress, want) {
				t.Fatalf("relay egress %+v", c.Egress)
			}
			return
		}
	}
	t.Fatal("no relay component")
}

func TestComposeOAuthVolume(t *testing.T) {
	in := authInputs(spec.AuthChoice{Method: "api_key", Secret: "K"}, spec.AuthChoice{Method: "subscription", Profile: "work"})
	in.OAuth = true
	b, err := Compose(in)
	if err != nil {
		t.Fatal(err)
	}
	var doc authDoc
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if v := doc.Volumes["auth-claude-code"]; v.Name != auth.Volume("claude-code", auth.DefaultProfile) || !v.External {
		t.Fatalf("claude volume %+v", v)
	}
	if v := doc.Volumes["auth-codex"]; v.Name != auth.Volume("codex", "work") {
		t.Fatalf("codex volume %+v", v)
	}
	found := false
	for _, v := range doc.Services["agent"].Volumes {
		if v.Source == "auth-claude-code" && v.Target == auth.VolumeDir+"/claude-code" {
			found = true
		}
	}
	if !found {
		t.Fatal("claude login volume not mounted")
	}
}

func TestDockerfileCodexMCPCredLink(t *testing.T) {
	link, target, _ := auth.MCPCredFile("codex")
	wantAll(t, string(AgentDockerfile(agentImg)), "ln -s "+target+" "+link)
}

func TestMCPDockerfileLockSumChangesTag(t *testing.T) {
	in := MCPImage{Kind: "package", Runtime: "r", From: DefaultBase, Context: "mcp-gh", Locked: true,
		Package: spec.Package{Eco: "npm", Name: "x"}, Version: "1.0.0", LockSum: "sha256:a"}
	a := ImageTag("t", []byte(mustDF(t, in)))
	in.LockSum = "sha256:b"
	if a == ImageTag("t", []byte(mustDF(t, in))) {
		t.Fatal("same tag for a different dependency tree")
	}
}
