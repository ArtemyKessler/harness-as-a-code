package codex

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render/rendertest"
)

func TestRenderGolden(t *testing.T) {
	for _, c := range []string{"minimal", "full", "local-layer"} {
		t.Run(c, func(t *testing.T) {
			r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", c))
			files, _, err := Render(r, fsys)
			if err != nil {
				t.Fatal(err)
			}
			rendertest.Golden(t, filepath.Join("testdata", "golden", c), files)
		})
	}
}

func TestPrefixRule(t *testing.T) {
	cases := []struct {
		perm string
		want []string
		ok   bool
	}{
		{"Bash(npm test)", []string{"npm", "test"}, true},
		{"Bash(curl:*)", []string{"curl"}, true},
		{"Bash(git push:*)", []string{"git", "push"}, true},
		{"Read(./.env*)", nil, false},
		{"mcp__github__get", nil, false},
	}
	for _, c := range cases {
		got, ok := Pattern(c.perm)
		if ok != c.ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v %v", c.perm, got, ok)
		}
	}
	rule, ok := PrefixRule("Bash(curl:*)", "forbidden")
	if !ok || rule != `prefix_rule(pattern = ["curl"], decision = "forbidden", justification = "denied by harness.yaml")` {
		t.Errorf("rule = %s", rule)
	}
}

func TestUnsupportedPermissionWarns(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "full"))
	_, warns, _ := Render(r, fsys)
	found := false
	for _, w := range warns {
		if w.Agent == "codex" && w.Feature == "permissions" && strings.Contains(w.Msg, "Read(./.env*)") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %v", warns)
	}
}

func TestAutonomyMapping(t *testing.T) {
	for c, want := range map[string][]string{
		"minimal":     {`approval_policy = 'never'`, `sandbox_mode = 'danger-full-access'`},
		"local-layer": {`approval_policy = 'on-request'`, `sandbox_mode = 'workspace-write'`},
	} {
		r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", c))
		files, _, _ := Render(r, fsys)
		cfg := string(files["/etc/codex/config.toml"])
		for _, w := range want {
			if !strings.Contains(cfg, w) {
				t.Errorf("%s: config lacks %s:\n%s", c, w, cfg)
			}
		}
	}
}

func TestRequirementsLockSettings(t *testing.T) {
	r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "full"))
	files, _, _ := Render(r, fsys)
	req := string(files["/etc/codex/requirements.toml"])
	for _, w := range []string{"allowed_approval_policies = ['never']", "allowed_sandbox_modes = ['danger-full-access']", "url = 'http://mcp-github:8080/mcp'", "decision = 'forbidden'", "memories = false"} {
		if !strings.Contains(req, w) {
			t.Errorf("requirements.toml lacks %q:\n%s", w, req)
		}
	}
	if _, ok := files["/etc/codex/managed_config.toml"]; !ok {
		t.Error("no managed_config.toml")
	}
}

func TestExactAllowNotWidened(t *testing.T) {
	if _, ok := PrefixRule("Bash(npm test)", "allow"); ok {
		t.Fatal("exact allow must not become a prefix allow")
	}
	if _, ok := PrefixRule("Bash(npm test)", "forbidden"); !ok {
		t.Fatal("exact deny should still become a prefix deny")
	}
}
