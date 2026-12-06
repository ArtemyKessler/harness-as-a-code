package claudecode

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render/rendertest"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func loginSettings(t *testing.T, c spec.AuthChoice, rule spec.AuthRule) map[string]any {
	t.Helper()
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "minimal"))
	if c.Method != "" {
		r.Effective.Auth = map[string]spec.AuthChoice{Agent: c}
	}
	r.Effective.AuthPolicy = map[string]spec.AuthRule{Agent: rule}
	files, _, err := Render(r, fsys)
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(files[ManagedDir+"/managed-settings.json"], &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRenderLoginSubscription(t *testing.T) {
	s := loginSettings(t, spec.AuthChoice{}, spec.AuthRule{})
	if s["forceLoginMethod"] != "claudeai" || s["apiKeyHelper"] != nil || s["forceLoginOrgUUID"] != nil {
		t.Fatalf("%v", s)
	}
}

func TestRenderLoginAPIKey(t *testing.T) {
	s := loginSettings(t, spec.AuthChoice{Method: "api_key", Secret: "K"}, spec.AuthRule{})
	if s["forceLoginMethod"] != "console" || s["apiKeyHelper"] != render.AuthKeyCmd {
		t.Fatalf("%v", s)
	}
	if render.AuthKeyCmd != "/usr/local/lib/hac/hac auth key claude-code" {
		t.Fatal(render.AuthKeyCmd)
	}
}

func TestRenderLoginSetupToken(t *testing.T) {
	s := loginSettings(t, spec.AuthChoice{Method: "setup_token", Secret: "K"}, spec.AuthRule{})
	if s["forceLoginMethod"] != "claudeai" || s["apiKeyHelper"] != nil {
		t.Fatalf("%v", s)
	}
}

func TestRenderLoginOrg(t *testing.T) {
	s := loginSettings(t, spec.AuthChoice{}, spec.AuthRule{Org: "3f1c-uuid"})
	if s["forceLoginOrgUUID"] != "3f1c-uuid" {
		t.Fatalf("%v", s)
	}
}
