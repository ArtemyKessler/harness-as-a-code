package policy

import (
	"testing"
	"testing/fstest"
)

func runtimeRules(t *testing.T, runtime string) []string {
	t.Helper()
	return checkDevEnvOnly(t, "version: 1\nruntime:\n"+runtime)
}

func TestRuntimeImageRequired(t *testing.T) {
	if vs := runtimeRules(t, "  base: harness/runtime/Dockerfile\n  image: ghcr.io/acme/app/hac-base\n"); len(vs) != 0 {
		t.Fatalf("valid runtime: %v", vs)
	}
	if vs := runtimeRules(t, "  base: harness/runtime/Dockerfile\n"); !hasDevRule(vs, "runtime.image") {
		t.Fatalf("base without image: %v", vs)
	}
	if vs := runtimeRules(t, "  image: ghcr.io/acme/app/hac-base\n"); !hasDevRule(vs, "runtime.image") {
		t.Fatalf("image without base: %v", vs)
	}
}

func TestRuntimeImageNoTag(t *testing.T) {
	for _, img := range []string{
		"ghcr.io/acme/app/hac-base:1",
		"ghcr.io/acme/app/hac-base@sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"Not A Repo",
	} {
		if vs := runtimeRules(t, "  base: harness/runtime/Dockerfile\n  image: \""+img+"\"\n"); !hasDevRule(vs, "runtime.image") {
			t.Errorf("%s: %v", img, vs)
		}
	}
}

func TestRuntimeContextNotRoot(t *testing.T) {
	for _, base := range []string{"Dockerfile", "./Dockerfile"} {
		if vs := runtimeRules(t, "  base: "+base+"\n  image: ghcr.io/acme/app/hac-base\n"); !hasDevRule(vs, "runtime.context") {
			t.Errorf("%s: %v", base, vs)
		}
	}
}

func TestRuntimeAttestNeedsGHCR(t *testing.T) {
	if vs := runtimeRules(t, "  base: harness/runtime/Dockerfile\n  image: registry.example.com/x/base\n  attest: true\n"); !hasDevRule(vs, "runtime.attest") {
		t.Fatalf("attest on non-ghcr: %v", vs)
	}
	if vs := runtimeRules(t, "  base: harness/runtime/Dockerfile\n  image: ghcr.io/acme/app/hac-base\n  attest: true\n"); len(vs) != 0 {
		t.Fatalf("attest on ghcr: %v", vs)
	}
}

func TestRuntimeLocalOnly(t *testing.T) {
	fsys := fstest.MapFS{
		"harness.yaml":       {Data: []byte("version: 1\n")},
		"harness.local.yaml": {Data: []byte("version: 1\nruntime: { image: ghcr.io/me/x }\n")},
	}
	_, vs, err := Resolve(fsys)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range vs {
		found = found || v.Rule == "local.field"
	}
	if !found {
		t.Fatalf("local runtime.image: %v", vs)
	}
}
