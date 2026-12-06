package sandbox

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestImagesPinned(t *testing.T) {
	re := regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)
	for _, img := range []string{EnvoyImage, DefaultBase} {
		if !re.MatchString(img) {
			t.Errorf("%s is not pinned by digest", img)
		}
	}
}

func TestProjectNameStable(t *testing.T) {
	a := ProjectName("/home/u/My App_x")
	if a != ProjectName("/home/u/My App_x") {
		t.Fatal("not stable")
	}
	if !regexp.MustCompile(`^hac-my-app-x-[0-9a-f]{8}$`).MatchString(a) {
		t.Fatalf("got %q", a)
	}
	if b := ProjectName("/other/My App_x"); b == a {
		t.Fatal("same basename in different dirs must differ")
	}
	if n := ProjectName("/x/" + strings.Repeat("a", 50)); len(n) != len("hac-")+20+1+8 {
		t.Fatalf("slug not truncated: %q", n)
	}
	if got := StateDir("/c", "hac-p-1"); got != "/c/hac/hac-p-1" {
		t.Fatal(got)
	}
}

const compTeam = `version: 1
agents: { claude-code: { version: "2.x" } }
network:
  egress: [api.anthropic.com]
  registries: [registry.npmjs.org]
mcp:
  github: { image: "ghcr.io/x/y:1", network: [db.internal:5432, api.github.com] }
  empty: { image: "ghcr.io/x/z:1", network: [] }
`

func TestComponents(t *testing.T) {
	cs, err := Components(resolved(t, compTeam, ""))
	if err != nil {
		t.Fatal(err)
	}
	want := []Component{
		// login hosts of the default Claude Code subscription join the team egress (agent login design §5.4)
		{Service: "agent", Egress: []spec.Dest{{Host: "api.anthropic.com", Port: 443}, {Host: "claude.ai", Port: 443}, {Host: "platform.claude.com", Port: 443}}, Registries: []string{"registry.npmjs.org"}},
		{Service: "mcp-empty"},
		{Service: "mcp-github", Egress: []spec.Dest{{Host: "api.github.com", Port: 443}, {Host: "db.internal", Port: 5432, TCP: true}}},
	}
	if !reflect.DeepEqual(cs, want) {
		t.Fatalf("got %+v", cs)
	}
}

func TestComponentsTCPPortClash(t *testing.T) {
	_, err := Components(resolved(t, `version: 1
agents: { claude-code: { version: "2.x" } }
mcp:
  db: { image: "ghcr.io/x/y:1", network: [a.internal:5432, b.internal:5432] }
`, ""))
	if err == nil || !strings.Contains(err.Error(), "tcp port 5432 used twice in mcp-db") {
		t.Fatalf("got %v", err)
	}
}
