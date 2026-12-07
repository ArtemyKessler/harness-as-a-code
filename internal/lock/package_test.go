package lock

import (
	"strings"
	"testing"
	"testing/fstest"
)

const pkgTeam = "version: 1\nmcp:\n  gh: { package: \"npm:x@^1\", network: [] }\n  py: { package: \"pypi:y>=2\", network: [] }\n"

func pkgFS(extra string) fstest.MapFS {
	return fstest.MapFS{"harness.yaml": {Data: []byte(pkgTeam + extra)}}
}

func genFiles(t *testing.T, fsys fstest.MapFS, f *fakes, prev *Lock, upgrade bool) (*Lock, map[string][]byte) {
	t.Helper()
	l, files, err := Generate(resolved(t, fsys), fsys, prev, f.resolvers(), Options{Upgrade: upgrade, HacVersion: "v0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	return l, files
}

// write puts generated lockfiles into fsys, as hac lock does.
func write(fsys fstest.MapFS, files map[string][]byte) {
	for p, b := range files {
		fsys[p] = &fstest.MapFile{Data: b}
	}
}

func TestGeneratePackageNew(t *testing.T) {
	f := newFakes()
	l, files := genFiles(t, pkgFS(""), f, nil, false)
	if got := l.Packages["mcp:gh"]; got != (PackagePin{Package: "npm:x@^1", Version: "1.4.2"}) {
		t.Fatalf("pin %+v", got)
	}
	if got := l.Packages["mcp:py"]; got != (PackagePin{Package: "pypi:y>=2", Version: "2.0.1"}) {
		t.Fatalf("pin %+v", got)
	}
	for _, p := range []string{"harness/locks/mcp-gh/package-lock.json", "harness/locks/mcp-gh/package.json", "harness/locks/mcp-py/requirements.txt"} {
		if _, ok := files[p]; !ok {
			t.Errorf("missing generated %s", p)
		}
		if !strings.HasPrefix(l.Files[p], "sha256:") {
			t.Errorf("files[%s] = %q", p, l.Files[p])
		}
	}
	if _, ok := l.Images["mcp:gh"]; ok {
		t.Error("package MCP pinned as an image")
	}
	if LockDir("gh") != "harness/locks/mcp-gh" {
		t.Error(LockDir("gh"))
	}
}

func TestGeneratePackageKeep(t *testing.T) {
	f := newFakes()
	fsys := pkgFS("")
	prev, files := genFiles(t, fsys, f, nil, false)
	write(fsys, files)
	f.fail = "package"
	l, files := genFiles(t, fsys, f, prev, false)
	if len(files) != 0 || l.Packages["mcp:gh"] != prev.Packages["mcp:gh"] || l.Files["harness/locks/mcp-gh/package-lock.json"] != prev.Files["harness/locks/mcp-gh/package-lock.json"] {
		t.Fatalf("not kept: files %v", files)
	}
}

func TestGeneratePackageMissingFile(t *testing.T) {
	f := newFakes()
	fsys := pkgFS("")
	prev, files := genFiles(t, fsys, f, nil, false)
	write(fsys, files)
	delete(fsys, "harness/locks/mcp-gh/package-lock.json")
	f.calls = map[string]int{}
	_, files = genFiles(t, fsys, f, prev, false)
	if f.calls["package"] != 1 {
		t.Fatalf("package resolver calls = %d", f.calls["package"])
	}
	if _, ok := files["harness/locks/mcp-gh/package-lock.json"]; !ok {
		t.Fatal("missing lockfile not regenerated")
	}
}

func TestGeneratePackageUpgrade(t *testing.T) {
	f := newFakes()
	fsys := pkgFS("")
	prev, files := genFiles(t, fsys, f, nil, false)
	write(fsys, files)
	f.calls = map[string]int{}
	f.pkgs["x"] = "1.5.0"
	l, _ := genFiles(t, fsys, f, prev, true)
	if f.calls["package"] != 2 || l.Packages["mcp:gh"].Version != "1.5.0" {
		t.Fatalf("calls %d, pin %+v", f.calls["package"], l.Packages["mcp:gh"])
	}
}

func TestGeneratePackagePersonalNotPinned(t *testing.T) {
	fsys := pkgFS("")
	fsys["harness.local.yaml"] = &fstest.MapFile{Data: []byte("version: 1\nmcp:\n  mine: { package: \"npm:x@1.0.0\", network: [] }\n")}
	l, files := genFiles(t, fsys, newFakes(), nil, false)
	if _, ok := l.Packages["mcp:mine"]; ok {
		t.Fatal("personal package pinned")
	}
	for p := range files {
		if strings.Contains(p, "mcp-mine") {
			t.Fatal("personal lockfile generated")
		}
	}
}

func TestGenerateURLNotPinned(t *testing.T) {
	fsys := fstest.MapFS{"harness.yaml": {Data: []byte("version: 1\nmcp:\n  r: { url: \"https://r.test/mcp\", auth: oauth, network: [] }\n")}}
	l, _ := genFiles(t, fsys, newFakes(), nil, false)
	if len(l.Images)+len(l.Packages) != 0 {
		t.Fatalf("url MCP pinned: %+v %+v", l.Images, l.Packages)
	}
	if vs, _ := Verify(resolved(t, fsys), fsys, l, "dev"); len(vs) != 0 {
		t.Fatal(vs)
	}
}

func TestVerifyPackage(t *testing.T) {
	f := newFakes()
	fsys := pkgFS("")
	l, files := genFiles(t, fsys, f, nil, false)
	write(fsys, files)
	if vs, _ := Verify(resolved(t, fsys), fsys, l, "dev"); len(vs) != 0 {
		t.Fatal(vs)
	}
	check := func(name string, mutate func(fstest.MapFS), rule, path string) {
		t.Helper()
		m := fstest.MapFS{}
		for k, v := range fsys {
			m[k] = v
		}
		mutate(m)
		vs, _ := Verify(resolved(t, m), m, l, "dev")
		for _, v := range vs {
			if v.Rule == rule && v.Path == path {
				return
			}
		}
		t.Errorf("%s: want %s at %s, got %v", name, rule, path, vs)
	}
	check("declaration changed", func(m fstest.MapFS) {
		m["harness.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(pkgTeam, "npm:x@^1", "npm:x@^2", 1))}
	}, "lock.stale", "mcp.gh")
	check("hand edit", func(m fstest.MapFS) {
		m["harness/locks/mcp-gh/package-lock.json"] = &fstest.MapFile{Data: []byte("{}")}
	}, "lock.hash-mismatch", "harness/locks/mcp-gh/package-lock.json")
	check("deleted", func(m fstest.MapFS) {
		delete(m, "harness/locks/mcp-py/requirements.txt")
	}, "lock.hash-mismatch", "harness/locks/mcp-py/requirements.txt")
}
