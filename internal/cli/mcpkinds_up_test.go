package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
)

const kindsYAML = `version: 1
agents: { claude-code: { version: "2.x" }, codex: { version: "0.x" } }
network: { egress: [api.anthropic.com] }
mcp:
  gh: { package: "npm:x@^1", args: [--ro], env: { MODE: ro }, network: [api.github.com] }
  linear: { url: "https://mcp.linear.app/mcp", auth: oauth, network: [] }
  remote: { url: "https://r.test/mcp", auth: header, headers: { Authorization: "Bearer ${R_TOKEN}" }, secrets: [R_TOKEN], network: [] }
`

const kindsLocal = `version: 1
secrets:
  R_TOKEN: { env: HAC_TEST_R }
mcp:
  py: { package: "pypi:y==2.0", network: [] }
`

func TestUpBuildsPackageAndURLMCPs(t *testing.T) {
	s := newSbx(t, map[string]string{"harness.yaml": kindsYAML, "harness.local.yaml": kindsLocal, "harness/tools/t.sh": ""})
	s.env["HAC_TEST_R"] = "r-secret"
	code, out, errOut := s.run("up")
	if code != 0 {
		t.Fatalf("up: %d\n%s\n%s", code, out, errOut)
	}
	abs := s.absDir()
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(abs, p))
		if err != nil {
			t.Fatalf("missing %s", p)
		}
		return string(b)
	}
	if lf := read(".hac/build/mcp-gh/package-lock.json"); lf != read("harness/locks/mcp-gh/package-lock.json") {
		t.Error("lockfile not copied into the build context")
	}
	npm := read(".hac/build/mcp-gh.Dockerfile")
	for _, w := range []string{"COPY mcp-gh/ /opt/mcp/", "npm ci", `CMD ["node","/opt/mcp/server","--ro"]`, "FROM " + sandbox.DefaultBase} {
		if !strings.Contains(npm, w) {
			t.Errorf("npm Dockerfile lacks %q:\n%s", w, npm)
		}
	}
	py := read(".hac/build/mcp-py.Dockerfile")
	if !strings.Contains(py, "FROM "+sandbox.UVImage) || !strings.Contains(py, "uv pip install --python /opt/mcp/venv y==2.0") {
		t.Errorf("pypi Dockerfile:\n%s", py)
	}
	relay := read(".hac/build/mcp-remote.Dockerfile")
	if !strings.Contains(relay, `"--upstream","https://r.test/mcp","--header","Authorization=Bearer ${R_TOKEN}"`) {
		t.Errorf("relay Dockerfile:\n%s", relay)
	}
	if _, err := os.Stat(filepath.Join(abs, ".hac/build/mcp-linear.Dockerfile")); err == nil {
		t.Error("oauth MCP got a container")
	}
	compose := read(".hac/compose.yaml")
	if strings.Contains(compose, "mcp-linear:") || !strings.Contains(compose, "MODE: ro") || strings.Contains(compose, "r-secret") {
		t.Errorf("compose:\n%s", compose)
	}
	if !strings.Contains(compose, "hac-auth-claude-code-default") {
		t.Error("oauth MCP: claude login volume not mounted")
	}
	if b, _ := os.ReadFile(filepath.Join(s.state, "secrets", "remote", "R_TOKEN")); string(b) != "r-secret" {
		t.Errorf("relay secret %q", b)
	}
}
