package resolve

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func TestNpmPackage(t *testing.T) {
	var got []string
	run := func(dir, name string, args ...string) error {
		got = append([]string{name}, args...)
		pj, _ := os.ReadFile(filepath.Join(dir, "package.json"))
		var m map[string]any
		if err := json.Unmarshal(pj, &m); err != nil || m["private"] != true {
			t.Errorf("package.json before install: %s", pj)
		}
		m["dependencies"] = map[string]string{"x": "1.4.2"}
		b, _ := json.MarshalIndent(m, "", "  ")
		_ = os.WriteFile(filepath.Join(dir, "package.json"), b, 0o644)
		return os.WriteFile(filepath.Join(dir, "package-lock.json"),
			[]byte(`{"lockfileVersion":3,"packages":{"":{"dependencies":{"x":"1.4.2"}},"node_modules/x":{"version":"1.4.2"}}}`), 0o644)
	}
	v, files, err := Package(run)(spec.Package{Eco: "npm", Name: "x", Spec: "^1"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"npm", "install", "--package-lock-only", "--ignore-scripts", "--save-exact", "--no-audit", "--no-fund", "x@^1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("args %v", got)
	}
	var pj struct {
		Private      bool
		Dependencies map[string]string
	}
	if err := json.Unmarshal(files["package.json"], &pj); err != nil || !pj.Private || pj.Dependencies["x"] != "1.4.2" {
		t.Errorf("package.json %s", files["package.json"])
	}
	if v != "1.4.2" || !strings.Contains(string(files["package-lock.json"]), "node_modules/x") {
		t.Errorf("v=%s files=%v", v, files)
	}
}

func TestNpmPackageNoSpec(t *testing.T) {
	var last string
	run := func(dir, name string, args ...string) error {
		last = args[len(args)-1]
		return os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte(`{"packages":{"node_modules/@s/x":{"version":"2.0.0"}}}`), 0o644)
	}
	v, _, err := Package(run)(spec.Package{Eco: "npm", Name: "@s/x"})
	if err != nil || v != "2.0.0" || last != "@s/x" {
		t.Fatalf("v=%s last=%s err=%v", v, last, err)
	}
}

func TestPypiPackage(t *testing.T) {
	var got []string
	run := func(dir, name string, args ...string) error {
		got = append([]string{name}, args...)
		in, _ := os.ReadFile(filepath.Join(dir, "requirements.in"))
		if string(in) != "x>=2\n" {
			t.Errorf("requirements.in %q", in)
		}
		return os.WriteFile(filepath.Join(dir, "requirements.txt"),
			[]byte("# generated\nanyio==4.0 \\\n    --hash=sha256:aa\nx==2.0.1 \\\n    --hash=sha256:bb\n"), 0o644)
	}
	v, files, err := Package(run)(spec.Package{Eco: "pypi", Name: "x", Spec: ">=2"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"uv", "pip", "compile", "--generate-hashes", "--universal", "--quiet", "-o", "requirements.txt", "requirements.in"}; !reflect.DeepEqual(got, want) {
		t.Errorf("args %v", got)
	}
	if v != "2.0.1" || !strings.Contains(string(files["requirements.txt"]), "--hash=sha256:bb") {
		t.Errorf("v=%s", v)
	}
}

func TestPypiNameNormalized(t *testing.T) {
	run := func(dir, name string, args ...string) error {
		return os.WriteFile(filepath.Join(dir, "requirements.txt"), []byte("mcp-server-fetch==2025.4.7 \\\n    --hash=sha256:aa\n"), 0o644)
	}
	if v, _, err := Package(run)(spec.Package{Eco: "pypi", Name: "MCP_Server_Fetch"}); err != nil || v != "2025.4.7" {
		t.Fatalf("v=%s err=%v", v, err)
	}
}

func TestPackageToolMissing(t *testing.T) {
	run := func(string, string, ...string) error { return &exec.Error{Name: "npm", Err: exec.ErrNotFound} }
	_, _, err := Package(run)(spec.Package{Eco: "npm", Name: "x", Spec: "^1"})
	if err == nil || !strings.Contains(err.Error(), "hac lock needs npm on the host to pin npm:x@^1") {
		t.Fatalf("err = %v", err)
	}
	_, _, err = Package(run)(spec.Package{Eco: "pypi", Name: "y"})
	if err == nil || !strings.Contains(err.Error(), "hac lock needs uv on the host to pin pypi:y") {
		t.Fatalf("err = %v", err)
	}
	if !errors.Is(err, exec.ErrNotFound) {
		t.Error("not wrapped")
	}
}
