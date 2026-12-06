package auth

import (
	"reflect"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestAuthTables(t *testing.T) {
	if got := Volume("codex", "work"); got != "hac-auth-codex-work" {
		t.Fatalf("Volume = %q", got)
	}
	if got := Hosts("claude-code", APIKey); !reflect.DeepEqual(got, []string{"api.anthropic.com"}) {
		t.Fatalf("Hosts = %v", got)
	}
	if got := Hosts("codex", Subscription); !reflect.DeepEqual(got, []string{"auth.openai.com", "chatgpt.com"}) {
		t.Fatalf("Hosts = %v", got)
	}
	if KeyFile(APIKey) != "api_key" || KeyFile(SetupToken) != "oauth_token" || KeyFile(Subscription) != "" {
		t.Fatal("KeyFile")
	}
	link, target := CredFile("codex")
	if link != "/home/agent/.codex/auth.json" || target != "/var/lib/hac/auth/codex/auth.json" {
		t.Fatalf("CredFile = %s %s", link, target)
	}
	ch := map[string]spec.AuthChoice{
		"codex":       {Method: APIKey, Secret: "K"},
		"claude-code": {Method: Subscription, Profile: "default"},
	}
	env := EnvValue(ch)
	if env != "claude-code=subscription:default,codex=api_key" {
		t.Fatalf("EnvValue = %q", env)
	}
	back := ParseEnv(env)
	if back["claude-code"] != (spec.AuthChoice{Method: Subscription, Profile: "default"}) || back["codex"].Method != APIKey {
		t.Fatalf("ParseEnv = %v", back)
	}
}

func TestAuthDefaults(t *testing.T) {
	e := spec.Harness{Agents: map[string]spec.Agent{"claude-code": {}, "codex": {}},
		Auth: map[string]spec.AuthChoice{"codex": {Method: APIKey, Secret: "K"}}}
	got := Effective(e)
	if got["claude-code"] != (spec.AuthChoice{Method: Subscription, Profile: DefaultProfile}) {
		t.Fatalf("claude default = %v", got["claude-code"])
	}
	if got["codex"] != (spec.AuthChoice{Method: APIKey, Secret: "K"}) {
		t.Fatalf("codex = %v", got["codex"])
	}
	e.Auth = map[string]spec.AuthChoice{"codex": {Method: Subscription}}
	if Effective(e)["codex"].Profile != DefaultProfile {
		t.Fatal("subscription without profile gets default")
	}
}

func TestValidProfile(t *testing.T) {
	for p, want := range map[string]bool{"work": true, "a-1": true, "Work": false, "../x": false, "-a": false, "": false,
		"abcdefghijabcdefghijabcdefghijab": true, "abcdefghijabcdefghijabcdefghijabc": false} {
		if ValidProfile(p) != want {
			t.Errorf("%q: want %v", p, want)
		}
	}
}
