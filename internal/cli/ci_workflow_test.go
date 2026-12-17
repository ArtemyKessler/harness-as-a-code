package cli

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var updateWorkflow = flag.Bool("update-workflow", false, "rewrite workflow golden files")

func initCI(t *testing.T, harness string, args ...string) (string, int, string, string) {
	t.Helper()
	dir := gitRepo(t, map[string]string{"harness.yaml": harness, "harness/runtime/Dockerfile": "FROM debian\n"})
	d := fakeDeps()
	d.HacVersion = "v0.2.0"
	code, out, e := runD(d, append([]string{"-C", dir, "init", "--ci"}, args...)...)
	return dir, code, out, e
}

func TestInitCIGolden(t *testing.T) {
	for name, c := range map[string]struct {
		harness string
		args    []string
	}{
		"hac.yml":        {planYAML, nil},
		"hac-base.yml":   {runtimeYAML, nil},
		"hac-attest.yml": {strings.Replace(runtimeYAML, "hac-base }", "hac-base, attest: true }", 1), []string{"--attest"}},
	} {
		dir, code, out, e := initCI(t, c.harness, c.args...)
		if code != 0 {
			t.Fatalf("%s: %d %s %s", name, code, out, e)
		}
		got, _ := os.ReadFile(filepath.Join(dir, ".github", "workflows", "hac.yml"))
		p := filepath.Join("testdata", "workflow", name)
		if *updateWorkflow {
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, got, 0o644)
		}
		want, _ := os.ReadFile(p)
		if string(got) != string(want) {
			t.Errorf("%s differs:\n%s", name, got)
		}
		if !strings.Contains(out, "/.github/workflows/hac.yml") {
			t.Errorf("CODEOWNERS hint lacks the workflow: %s", out)
		}
	}
}

func TestInitCINoOverwrite(t *testing.T) {
	dir, code, _, _ := initCI(t, planYAML)
	if code != 0 {
		t.Fatal("first init --ci failed")
	}
	d := fakeDeps()
	if code, _, e := runD(d, "-C", dir, "init", "--ci"); code == 0 || !strings.Contains(e, "already exists") {
		t.Fatalf("overwrite: %d %s", code, e)
	}
	if code, _, e := runD(d, "-C", dir, "init", "--ci", "--force"); code != 0 {
		t.Fatalf("--force: %s", e)
	}
}

func TestInitCIOriginSuggestion(t *testing.T) {
	noImage := "version: 1\nruntime: { base: harness/runtime/Dockerfile }\n"
	for url, want := range map[string]string{
		"https://github.com/Acme/My-App.git": "runtime.image: ghcr.io/acme/my-app/hac-base",
		"git@github.com:Acme/My-App.git":     "runtime.image: ghcr.io/acme/my-app/hac-base",
	} {
		dir := gitRepo(t, map[string]string{"harness.yaml": noImage, "harness/runtime/Dockerfile": "FROM debian\n"})
		exec.Command("git", "-C", dir, "remote", "add", "origin", url).Run()
		code, out, e := run("-C", dir, "init", "--ci")
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("%s: %d %s %s", url, code, out, e)
		}
		b, _ := os.ReadFile(filepath.Join(dir, "harness.yaml"))
		if string(b) != noImage {
			t.Error("harness.yaml was edited")
		}
	}
}

func TestWorkflowSafety(t *testing.T) {
	sha := regexp.MustCompile(`^[^@]+@[0-9a-f]{40}$`)
	for _, args := range [][]string{nil, {"--attest"}} {
		h := runtimeYAML
		if len(args) > 0 {
			h = strings.Replace(runtimeYAML, "hac-base }", "hac-base, attest: true }", 1)
		}
		dir, code, _, e := initCI(t, h, args...)
		if code != 0 {
			t.Fatal(e)
		}
		raw, _ := os.ReadFile(filepath.Join(dir, ".github", "workflows", "hac.yml"))
		if strings.Contains(string(raw), "pull_request_target") {
			t.Fatal("pull_request_target")
		}
		var wf struct {
			On          map[string]map[string]any `yaml:"on"`
			Permissions map[string]any            `yaml:"permissions"`
			Jobs        map[string]struct {
				Steps []struct {
					Uses string         `yaml:"uses"`
					With map[string]any `yaml:"with"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &wf); err != nil {
			t.Fatal(err)
		}
		for ev, cfg := range wf.On {
			if _, ok := cfg["paths"]; ok {
				t.Errorf("%s has paths", ev)
			}
		}
		if wf.Permissions == nil || len(wf.Permissions) != 0 {
			t.Errorf("top-level permissions %v", wf.Permissions)
		}
		for name, j := range wf.Jobs {
			for _, s := range j.Steps {
				if s.Uses == "" || strings.HasPrefix(s.Uses, "ArtemyKessler/harness-as-a-code/setup-hac@") {
					continue
				}
				if !sha.MatchString(s.Uses) {
					t.Errorf("%s: %s not pinned by SHA", name, s.Uses)
				}
				if strings.HasPrefix(s.Uses, "actions/checkout@") && s.With["persist-credentials"] != false {
					t.Errorf("%s: checkout without persist-credentials: false", name)
				}
			}
		}
	}
}
