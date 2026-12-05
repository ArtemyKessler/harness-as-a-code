package lock

import (
	"bytes"
	"strings"
	"testing"
)

const hex64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func sample() *Lock {
	return &Lock{
		LockVersion: 1,
		Hac:         "v0.1.0",
		Agents:      map[string]AgentPin{"codex": {Range: "0.x", Package: "@openai/codex", Version: "0.9.1"}},
		Images: map[string]ImagePin{
			"mcp:github": {Ref: "ghcr.io/x:1", Digest: "sha256:" + hex64},
			"runtime":    {Ref: "harness/Dockerfile", Dockerfile: "sha256:" + hex64},
		},
		Skills: map[string]SkillPin{"git+https://h/x@v1": {Commit: hex64[:40], SHA256: "sha256:" + hex64}},
		Files:  map[string]string{"harness/tools/t": "sha256:" + hex64},
	}
}

func TestLockRoundTrip(t *testing.T) {
	a := sample().Marshal()
	l, err := Parse(a)
	if err != nil {
		t.Fatal(err)
	}
	if b := l.Marshal(); !bytes.Equal(a, b) {
		t.Fatalf("round trip differs:\n%s\n%s", a, b)
	}
	if strings.Index(string(a), `"agents"`) > strings.Index(string(a), `"files"`) || !bytes.HasSuffix(a, []byte("}\n")) {
		t.Fatalf("not sorted / no newline:\n%s", a)
	}
}

func TestParseRejectsUnknownField(t *testing.T) {
	if _, err := Parse([]byte(`{"lockVersion":1,"bogus":1}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := Parse([]byte(`{"lockVersion":2}`)); err == nil {
		t.Fatal("lockVersion 2 accepted")
	}
}

func TestCheckInvalid(t *testing.T) {
	if vs := sample().Check(); len(vs) != 0 {
		t.Fatalf("clean sample: %v", vs)
	}
	l := sample()
	l.Images["mcp:github"] = ImagePin{Ref: "x", Digest: "sha256:abc"}
	l.Skills["git+https://h/x@v1"] = SkillPin{Commit: "xyz", SHA256: "sha256:" + hex64}
	l.Agents["codex"] = AgentPin{Range: "0.x", Package: "p", Version: "2.x"}
	l.Files["harness/tools/t"] = "md5:1"
	got := map[string]bool{}
	for _, v := range l.Check() {
		if v.Rule != "lock.invalid" {
			t.Errorf("rule %s", v.Rule)
		}
		got[v.Path] = true
	}
	for _, p := range []string{"images.mcp:github.digest", "skills.git+https://h/x@v1.commit", "agents.codex.version", "files.harness/tools/t"} {
		if !got[p] {
			t.Errorf("no violation at %s: %v", p, got)
		}
	}
}
