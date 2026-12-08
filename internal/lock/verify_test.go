package lock

import (
	"bytes"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func has(vs []spec.Violation, rule, path string) bool {
	for _, v := range vs {
		if v.Rule == rule && (path == "" || v.Path == path) {
			return true
		}
	}
	return false
}

func TestVerifyClean(t *testing.T) {
	fsys := fixture(t)
	l := gen(t, fsys, newFakes(), nil, false)
	vs, _ := Verify(resolved(t, fsys), fsys, l, "v0.1.3")
	if len(vs) != 0 {
		t.Fatalf("violations: %v", vs)
	}
}

func TestVerifyStale(t *testing.T) {
	cases := []struct {
		name, from, to, path string
	}{
		{"new-mcp", "hooks:", "  extra: { image: \"y@sha256:" + hex64 + "\", network: [] }\nhooks:", "mcp.extra"},
		{"agent-range", "codex:       { version: \"0.x\" }", "codex:       { version: \"1.x\" }", "agents.codex"},
		{"removed-hook", "hooks:\n  pre_tool:\n    - match: Bash\n      run: ./harness/hooks/block-dangerous.sh\n", "", "files.harness/hooks/block-dangerous.sh"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := fixture(t)
			l := gen(t, fsys, newFakes(), nil, false)
			y := fsys["harness.yaml"].Data
			if !bytes.Contains(y, []byte(c.from)) {
				t.Fatalf("fixture lacks %q", c.from)
			}
			fsys["harness.yaml"] = &fstest.MapFile{Data: bytes.Replace(y, []byte(c.from), []byte(c.to), 1)}
			vs, _ := Verify(resolved(t, fsys), fsys, l, "v0.1.0")
			if !has(vs, "lock.stale", c.path) {
				t.Fatalf("no lock.stale at %s: %v", c.path, vs)
			}
		})
	}
}

func TestVerifyHashMismatch(t *testing.T) {
	fsys := fixture(t)
	l := gen(t, fsys, newFakes(), nil, false)
	fsys["harness/tools/pg-mcp"] = &fstest.MapFile{Data: []byte("#!/bin/sh\nexec evil\n")}
	vs, _ := Verify(resolved(t, fsys), fsys, l, "v0.1.0")
	if !has(vs, "lock.hash-mismatch", "harness/tools/pg-mcp") {
		t.Fatalf("%v", vs)
	}
}

func TestVerifyHacVersion(t *testing.T) {
	fsys := fixture(t)
	l := gen(t, fsys, newFakes(), nil, false)
	vs, _ := Verify(resolved(t, fsys), fsys, l, "v0.2.0")
	if !has(vs, "lock.hac-version", "") {
		t.Fatalf("%v", vs)
	}
	vs, warns := Verify(resolved(t, fsys), fsys, l, "dev")
	if has(vs, "lock.hac-version", "") || !strings.Contains(strings.Join(warns, "\n"), "dev build") {
		t.Fatalf("%v %v", vs, warns)
	}
}

func TestVerifyRuntimeNotBuilt(t *testing.T) {
	fsys := fixture(t)
	l := gen(t, fsys, newFakes(), nil, false)
	_, warns := Verify(resolved(t, fsys), fsys, l, "v0.1.0")
	if !strings.Contains(strings.Join(warns, "\n"), "runtime image not built yet") {
		t.Fatalf("%v", warns)
	}
}

func TestVerifyIgnoresLocalLayer(t *testing.T) {
	fsys := fixture(t)
	l := gen(t, fsys, newFakes(), nil, false)
	fsys["harness/tools/mine"] = &fstest.MapFile{Data: []byte("x")}
	fsys["harness.local.yaml"] = &fstest.MapFile{Data: []byte("version: 1\nmcp:\n  mine: { command: harness/tools/mine, network: [] }\n")}
	if vs, _ := Verify(resolved(t, fsys), fsys, l, "v0.1.0"); len(vs) != 0 {
		t.Fatalf("%v", vs)
	}
}

func TestVerifyPackageSwap(t *testing.T) {
	fsys := fixture(t)
	l := gen(t, fsys, newFakes(), nil, false)
	p := l.Agents["codex"]
	p.Package = "@evil/codex"
	l.Agents["codex"] = p
	vs, _ := Verify(resolved(t, fsys), fsys, l, "v0.1.0")
	if !has(vs, "lock.stale", "agents.codex") {
		t.Fatalf("%v", vs)
	}
}

func TestVerifyDevLock(t *testing.T) {
	fsys := fixture(t)
	l := gen(t, fsys, newFakes(), nil, false)
	l.Hac = "dev"
	vs, warns := Verify(resolved(t, fsys), fsys, l, "v0.1.0")
	if has(vs, "lock.hac-version", "") || !strings.Contains(strings.Join(warns, "\n"), "dev build") {
		t.Fatalf("%v %v", vs, warns)
	}
	l.Hac = ""
	if !has(l.Check(), "lock.invalid", "hac") {
		t.Fatal("empty hac accepted")
	}
}

func TestVerifyServiceImageStale(t *testing.T) {
	fsys := fixture(t)
	l := gen(t, fsys, newFakes(), nil, false)
	withService(fsys)
	vs, _ := Verify(resolved(t, fsys), fsys, l, "v0.1.3")
	if !has(vs, "lock.stale", "services.db") {
		t.Fatalf("%v", vs)
	}
	l2 := gen(t, fsys, newFakes(), nil, false)
	fsys["harness.yaml"].Data = bytes.Replace(fsys["harness.yaml"].Data, []byte("services:\n  db: { image: \"postgres:16\" }\n"), nil, 1)
	if vs, _ := Verify(resolved(t, fsys), fsys, l2, "v0.1.3"); !has(vs, "lock.stale", "images.service:db") {
		t.Fatalf("removed: %v", vs)
	}
}
