package codex

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render/rendertest"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestRenderLoginCodex(t *testing.T) {
	for _, c := range []struct {
		choice spec.AuthChoice
		rule   spec.AuthRule
		want   []string
		absent string
	}{
		{spec.AuthChoice{}, spec.AuthRule{}, []string{"forced_login_method = 'chatgpt'", "cli_auth_credentials_store = 'file'"}, "forced_chatgpt_workspace_id"},
		{spec.AuthChoice{Method: "api_key", Secret: "K"}, spec.AuthRule{}, []string{"forced_login_method = 'api'", "cli_auth_credentials_store = 'file'"}, "chatgpt"},
		{spec.AuthChoice{}, spec.AuthRule{Workspace: "ws_1"}, []string{"forced_chatgpt_workspace_id = 'ws_1'"}, ""},
	} {
		r, fsys := rendertest.Resolve(t, filepath.Join("..", "testdata", "in", "minimal"))
		if c.choice.Method != "" {
			r.Effective.Auth = map[string]spec.AuthChoice{Agent: c.choice}
		}
		r.Effective.AuthPolicy = map[string]spec.AuthRule{Agent: c.rule}
		files, _, err := Render(r, fsys)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"config.toml", "managed_config.toml"} {
			s := string(files[SystemDir+"/"+f])
			for _, w := range c.want {
				if !strings.Contains(s, w) {
					t.Errorf("%s: no %q in\n%s", f, w, s)
				}
			}
			if c.absent != "" && strings.Contains(s, c.absent) {
				t.Errorf("%s: unexpected %q in\n%s", f, c.absent, s)
			}
		}
	}
}
