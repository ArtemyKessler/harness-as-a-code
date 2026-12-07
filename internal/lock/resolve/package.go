package resolve

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Runner runs a host tool in dir.
type Runner func(dir, name string, args ...string) error

// ExecRunner runs tools with os/exec; their output goes to stderr only on failure.
func ExecRunner(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if out.Len() > 0 {
			return fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(out.String()))
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

// Package resolves package MCPs with the host's npm (npm:) or uv (pypi:) into an exact
// version and lockfiles: package.json + package-lock.json, or requirements.txt with hashes.
func Package(run Runner) func(spec.Package) (string, map[string][]byte, error) {
	return func(p spec.Package) (string, map[string][]byte, error) {
		dir, err := os.MkdirTemp("", "hac-pkg-")
		if err != nil {
			return "", nil, err
		}
		defer os.RemoveAll(dir)
		tool := "npm"
		if p.Eco == "pypi" {
			tool = "uv"
		}
		v, files, err := resolvePackage(run, dir, p)
		if errors.Is(err, exec.ErrNotFound) {
			return "", nil, fmt.Errorf("hac lock needs %s on the host to pin %s: %w", tool, p, err)
		}
		return v, files, err
	}
}

func resolvePackage(run Runner, dir string, p spec.Package) (string, map[string][]byte, error) {
	read := func(names ...string) (map[string][]byte, error) {
		out := map[string][]byte{}
		for _, n := range names {
			b, err := os.ReadFile(filepath.Join(dir, n))
			if err != nil {
				return nil, err
			}
			out[n] = b
		}
		return out, nil
	}
	switch p.Eco {
	case "npm":
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte("{\"private\": true}\n"), 0o644); err != nil {
			return "", nil, err
		}
		ref := p.Name
		if p.Spec != "" {
			ref += "@" + p.Spec
		}
		if err := run(dir, "npm", "install", "--package-lock-only", "--ignore-scripts", "--save-exact", "--no-audit", "--no-fund", ref); err != nil {
			return "", nil, err
		}
		files, err := read("package.json", "package-lock.json")
		if err != nil {
			return "", nil, err
		}
		var lf struct {
			Packages map[string]struct{ Version string } `json:"packages"`
		}
		if err := json.Unmarshal(files["package-lock.json"], &lf); err != nil {
			return "", nil, fmt.Errorf("package-lock.json: %w", err)
		}
		v := lf.Packages["node_modules/"+p.Name].Version
		if v == "" {
			return "", nil, fmt.Errorf("package-lock.json has no node_modules/%s", p.Name)
		}
		return v, files, nil
	case "pypi":
		if err := os.WriteFile(filepath.Join(dir, "requirements.in"), []byte(p.Name+p.Spec+"\n"), 0o644); err != nil {
			return "", nil, err
		}
		if err := run(dir, "uv", "pip", "compile", "--generate-hashes", "--universal", "--quiet", "-o", "requirements.txt", "requirements.in"); err != nil {
			return "", nil, err
		}
		files, err := read("requirements.txt")
		if err != nil {
			return "", nil, err
		}
		v := pinnedVersion(files["requirements.txt"], p.Name)
		if v == "" {
			return "", nil, fmt.Errorf("requirements.txt does not pin %s", p.Name)
		}
		return v, files, nil
	}
	return "", nil, fmt.Errorf("unknown ecosystem %q", p.Eco)
}

var nonAlnum = regexp.MustCompile(`[-_.]+`)

// normalize is the PEP 503 name normalization.
func normalize(name string) string { return strings.ToLower(nonAlnum.ReplaceAllString(name, "-")) }

func pinnedVersion(req []byte, name string) string {
	want := normalize(name)
	sc := bufio.NewScanner(bytes.NewReader(req))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		n, rest, ok := strings.Cut(line, "==")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		if i := strings.Index(n, "["); i >= 0 {
			n = n[:i]
		}
		if normalize(strings.TrimSpace(n)) == want {
			return strings.Fields(strings.TrimSuffix(rest, "\\"))[0]
		}
	}
	return ""
}
