package lock

import (
	"errors"
	"strings"
	"testing"
)

const ctxA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const ctxB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const baseImage = "ghcr.io/acme/app/hac-base"

func goodInfo(ctx string) ImageInfo {
	return ImageInfo{Digest: "sha256:" + hex64, Platforms: []string{"linux/amd64", "linux/arm64"},
		Labels: map[string]string{"dev.hac.context": ctx}}
}

func genRT(t *testing.T, f *fakes, prev *Lock, ctx, only string) (*Lock, []string) {
	t.Helper()
	fsys := fixture(t)
	var warns []string
	l, _, err := Generate(resolved(t, fsys), fsys, prev, f.resolvers(), Options{HacVersion: "v0.1.0",
		Runtime: &RuntimeInput{Context: ctx}, Only: only, Warn: func(s string) { warns = append(warns, s) }})
	if err != nil {
		t.Fatal(err)
	}
	return l, warns
}

func TestBaseTag(t *testing.T) {
	if got := BaseTag(baseImage, ctxA); got != baseImage+":ctx-"+strings.Repeat("a", 64) {
		t.Fatal(got)
	}
}

func TestRuntimePinFindsDigestByTag(t *testing.T) {
	f := newFakes()
	f.images = map[string]ImageInfo{BaseTag(baseImage, ctxA): goodInfo(ctxA)}
	l, warns := genRT(t, f, nil, ctxA, "")
	if p := l.Images["runtime"]; p.Digest != "sha256:"+hex64 || p.Context != ctxA || p.Image != baseImage || p.Ref != "harness/Dockerfile" || p.Dockerfile != "" {
		t.Fatalf("pin %+v warns %v", p, warns)
	}
	if f.calls["image"] != 1 {
		t.Fatalf("image calls %d", f.calls["image"])
	}
}

func TestRuntimePinKeepsDigest(t *testing.T) {
	f := newFakes()
	f.images = map[string]ImageInfo{BaseTag(baseImage, ctxA): goodInfo(ctxA)}
	l, _ := genRT(t, f, nil, ctxA, "")
	f.calls = map[string]int{}
	l2, _ := genRT(t, f, l, ctxA, "")
	if f.calls["image"] != 0 || l2.Images["runtime"].Digest != l.Images["runtime"].Digest {
		t.Fatalf("calls %v pin %+v", f.calls, l2.Images["runtime"])
	}
	// context changed, not built yet
	l3, warns := genRT(t, f, l, ctxB, "")
	if l3.Images["runtime"].Digest != "" || !strings.Contains(strings.Join(warns, "\n"), "not built yet") {
		t.Fatalf("pin %+v warns %v", l3.Images["runtime"], warns)
	}
}

func TestRuntimeNotBuilt(t *testing.T) {
	l, warns := genRT(t, newFakes(), nil, ctxA, "")
	if l.Images["runtime"].Digest != "" || !strings.Contains(strings.Join(warns, "\n"), "wait for the CI job base-image") {
		t.Fatalf("pin %+v warns %v", l.Images["runtime"], warns)
	}
}

func TestRuntimePinRejectsMissingArm64(t *testing.T) {
	f := newFakes()
	info := goodInfo(ctxA)
	info.Platforms = []string{"linux/amd64"}
	f.images = map[string]ImageInfo{BaseTag(baseImage, ctxA): info}
	l, warns := genRT(t, f, nil, ctxA, "")
	if l.Images["runtime"].Digest != "" || !strings.Contains(strings.Join(warns, "\n"), "linux/arm64") {
		t.Fatalf("pin %+v warns %v", l.Images["runtime"], warns)
	}
}

func TestRuntimePinRejectsLabelMismatch(t *testing.T) {
	f := newFakes()
	f.images = map[string]ImageInfo{BaseTag(baseImage, ctxA): goodInfo(ctxB)}
	l, warns := genRT(t, f, nil, ctxA, "")
	if l.Images["runtime"].Digest != "" || !strings.Contains(strings.Join(warns, "\n"), "dev.hac.context") {
		t.Fatalf("pin %+v warns %v", l.Images["runtime"], warns)
	}
}

func TestOnlyRuntimeTouchesNothingElse(t *testing.T) {
	f := newFakes()
	prev := gen(t, fixture(t), f, nil, false)
	prev.Agents["codex"] = AgentPin{Range: "0.x", Package: "@openai/codex", Version: "0.8.0"} // stale on purpose
	prev.Hac = "v0.1.3"
	f.fail = "versions"
	f.calls = map[string]int{}
	f.images = map[string]ImageInfo{BaseTag(baseImage, ctxA): goodInfo(ctxA)}
	l, _ := genRT(t, f, prev, ctxA, "runtime")
	if l.Agents["codex"].Version != "0.8.0" || l.Hac != "v0.1.3" || len(l.Skills) != len(prev.Skills) || len(l.Files) != len(prev.Files) {
		t.Fatalf("other pins changed: %+v", l)
	}
	if l.Images["runtime"].Digest != "sha256:"+hex64 || f.calls["image"] != 1 || f.calls["versions"]+f.calls["digest"]+f.calls["git"]+f.calls["package"] != 0 {
		t.Fatalf("pin %+v calls %v", l.Images["runtime"], f.calls)
	}
}

func TestLegacyRuntimePin(t *testing.T) {
	l, err := Parse([]byte(`{"lockVersion":1,"hac":"v0.1.0","agents":{},"images":{"runtime":{"ref":"harness/Dockerfile","digest":"","dockerfile":"sha256:` + hex64 + `"}},"skills":{},"files":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	fsys := fixture(t)
	vs, _ := VerifyRuntime(resolved(t, fsys).Team, l, ctxA)
	if !has(vs, "lock.legacy-runtime", "") {
		t.Fatalf("%v", vs)
	}
}

func TestVerifyRuntimeContextChanged(t *testing.T) {
	f := newFakes()
	f.images = map[string]ImageInfo{BaseTag(baseImage, ctxA): goodInfo(ctxA)}
	l, _ := genRT(t, f, nil, ctxA, "")
	team := resolved(t, fixture(t)).Team
	if vs, warns := VerifyRuntime(team, l, ctxA); len(vs) != 0 || len(warns) != 0 {
		t.Fatalf("%v %v", vs, warns)
	}
	if vs, _ := VerifyRuntime(team, l, ctxB); !has(vs, "lock.hash-mismatch", "") || !strings.Contains(vs[0].Msg, "build context changed") {
		t.Fatalf("%v", vs)
	}
	nl, _ := genRT(t, newFakes(), nil, ctxA, "")
	if _, warns := VerifyRuntime(team, nl, ctxA); !strings.Contains(strings.Join(warns, "\n"), "not built yet") {
		t.Fatalf("%v", warns)
	}
	team.Runtime.Image = "ghcr.io/other/x" // team is a fresh copy per resolved()
	if vs, _ := VerifyRuntime(team, l, ctxA); !has(vs, "lock.stale", "") {
		t.Fatalf("image change: %v", vs)
	}
}

func TestCheckImage(t *testing.T) {
	if err := CheckImage(goodInfo(ctxA), ctxA); err != nil {
		t.Fatal(err)
	}
	if err := CheckImage(ImageInfo{}, ctxA); err == nil || !errors.Is(err, ErrImageMismatch) {
		t.Fatalf("%v", err)
	}
}

func TestRuntimeNoAccessWarns(t *testing.T) {
	f := newFakes()
	res := f.resolvers()
	res.Image = func(string) (ImageInfo, error) { return ImageInfo{}, ErrImageNoAccess }
	fsys := fixture(t)
	var warns []string
	l, _, err := Generate(resolved(t, fsys), fsys, nil, res, Options{HacVersion: "v0.1.0",
		Runtime: &RuntimeInput{Context: ctxA}, Warn: func(s string) { warns = append(warns, s) }})
	if err != nil || l.Images["runtime"].Digest != "" || !strings.Contains(strings.Join(warns, "\n"), "docker login ghcr.io") {
		t.Fatalf("err %v warns %v", err, warns)
	}
}
