package policy

import (
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

const authTeam = "version: 1\nagents: { claude-code: { version: \"1\" }, codex: { version: \"1\" } }\n"

func checkLayers(t *testing.T, team, local string) []spec.Violation {
	t.Helper()
	fsys := fstest.MapFS{"harness.yaml": {Data: []byte(team)}, "harness.local.yaml": {Data: []byte(local)}}
	tr, err := spec.Load(fsys, "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	lr, err := spec.Load(fsys, "harness.local.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r, vs := spec.Merge(tr, lr)
	if len(vs) != 0 {
		t.Fatal(vs)
	}
	return Check(r, fsys)
}

func TestAuthPolicyViolations(t *testing.T) {
	sec := "secrets: { K: { env: X } }\n"
	for name, c := range map[string]struct{ team, local, rule, path string }{
		"unknown method":    {"", "auth: { codex: { method: setup_token, secret: K } }\n" + sec, "auth.method", "auth.codex"},
		"not allowed":       {"auth_policy: { codex: { methods: [subscription] } }\n", "auth: { codex: { method: api_key, secret: K } }\n" + sec, "auth.method", "auth.codex"},
		"no secret":         {"", "auth: { codex: { method: api_key } }\n", "auth.secret", "auth.codex"},
		"unknown secret":    {"", "auth: { codex: { method: api_key, secret: NOPE } }\n" + sec, "auth.secret", "auth.codex"},
		"secret on sub":     {"", "auth: { codex: { method: subscription, secret: K } }\n" + sec, "auth.secret", "auth.codex"},
		"profile on key":    {"", "auth: { codex: { method: api_key, secret: K, profile: work } }\n" + sec, "auth.profile", "auth.codex"},
		"org with key":      {"auth_policy: { claude-code: { org: o } }\n", "auth: { claude-code: { method: api_key, secret: K } }\n" + sec, "auth.org-key", "auth.claude-code"},
		"unknown agent":     {"", "auth: { gemini: { method: subscription } }\n", "auth.agent", "auth.gemini"},
		"policy agent":      {"auth_policy: { gemini: { methods: [subscription] } }\n", "", "auth.agent", "auth_policy.gemini"},
		"policy bad method": {"auth_policy: { codex: { methods: [magic] } }\n", "", "auth.method", "auth_policy.codex"},
	} {
		vs := checkLayers(t, authTeam+c.team, "version: 1\n"+c.local)
		if !has(vs, c.rule, c.path) {
			t.Errorf("%s: want %s at %s, got %v", name, c.rule, c.path, vs)
		}
	}
	ok := checkLayers(t, authTeam+"auth_policy: { codex: { methods: [subscription, api_key] } }\n",
		"version: 1\nauth: { codex: { method: api_key, secret: K }, claude-code: { method: subscription, profile: work } }\nsecrets: { K: { env: X } }\n")
	for _, v := range ok {
		if len(v.Rule) > 5 && v.Rule[:5] == "auth." {
			t.Fatalf("unexpected %v", v)
		}
	}
}

func TestAuthProfileName(t *testing.T) {
	for p, bad := range map[string]bool{"work": false, "a-1": false, "Work": true, "../x": true, "-a": true, "abcdefghijabcdefghijabcdefghijabc": true} {
		vs := checkLayers(t, authTeam, "version: 1\nauth: { claude-code: { method: subscription, profile: \""+p+"\" } }\n")
		if has(vs, "auth.profile", "auth.claude-code") != bad {
			t.Errorf("%q: bad=%v, got %v", p, bad, vs)
		}
	}
}

func TestSecretSourceExactlyOne(t *testing.T) {
	for src, bad := range map[string]bool{
		"{ env: X, file: y }":          true,
		"{}":                           true,
		"{ keychain: { account: x } }": true,
		"{ keychain: { service: s } }": false,
		"{ env: X }":                   false,
		"{ file: ~/k }":                false,
	} {
		vs := checkLayers(t, authTeam, "version: 1\nsecrets: { K: "+src+" }\n")
		if has(vs, "secrets.source", "secrets.K") != bad {
			t.Errorf("%s: bad=%v, got %v", src, bad, vs)
		}
	}
}
