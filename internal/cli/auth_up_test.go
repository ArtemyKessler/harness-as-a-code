package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestWriteAuthClearsStale(t *testing.T) {
	p := sandboxPaths{state: t.TempDir()}
	d := Deps{Getenv: func(string) string { return "sk-1" }}
	e := spec.Harness{Agents: map[string]spec.Agent{"codex": {}},
		Auth:    map[string]spec.AuthChoice{"codex": {Method: "api_key", Secret: "K"}},
		Secrets: map[string]spec.SecretSource{"K": {Env: "X"}}}
	if err := writeAuth(context.Background(), p, d, e, io.Discard); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(p.state, "auth", "codex", "api_key")
	if b, err := os.ReadFile(f); err != nil || string(b) != "sk-1" {
		t.Fatalf("%q %v", b, err)
	}
	if st, _ := os.Stat(f); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	e.Auth = nil
	if err := writeAuth(context.Background(), p, d, e, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Fatal("stale key kept")
	}
}

func TestWriteAuthEmptyKey(t *testing.T) {
	p := sandboxPaths{state: t.TempDir()}
	d := Deps{Getenv: func(string) string { return "" }}
	e := spec.Harness{Agents: map[string]spec.Agent{"claude-code": {}},
		Auth:    map[string]spec.AuthChoice{"claude-code": {Method: "setup_token", Secret: "K"}},
		Secrets: map[string]spec.SecretSource{"K": {Env: "X"}}}
	var out strings.Builder
	if err := writeAuth(context.Background(), p, d, e, &out); err == nil || !strings.Contains(out.String(), "secrets.missing") {
		t.Fatalf("err=%v out=%s", err, out.String())
	}
}

func TestUpCreatesAuthVolume(t *testing.T) {
	s := newSbx(t, nil)
	s.dock.failOn = "volume inspect hac-auth-claude-code-default"
	if code, out, e := s.run("up"); code != 0 {
		t.Fatalf("up: %d %s %s", code, out, e)
	}
	if !s.dock.called("volume create --label dev.hac.auth=claude-code hac-auth-claude-code-default") {
		t.Fatalf("calls %v", s.dock.calls)
	}
	if s.dock.called("volume create --label dev.hac.auth=codex") {
		t.Fatal("codex volume exists (inspect succeeded) but was created again")
	}
	s.dock.calls = nil
	s.dock.failOn = ""
	if code, _, _ := s.run("down", "--volumes", "--force"); code != 0 {
		t.Fatal("down")
	}
	if s.dock.called("hac-auth-") {
		t.Fatalf("down touched login volumes: %v", s.dock.calls)
	}
}
