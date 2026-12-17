package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

const okYAML = "version: 1\nagents: { claude-code: { version: \"2.x\" }, codex: { version: \"0.x\" } }\nmcp:\n  github: { image: \"ghcr.io/x@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\", network: [api.github.com] }\npermissions: { allow: [\"Bash(npm test)\"] }\nnetwork: { egress: [api.anthropic.com] }\n"

func repo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// fakeDeps resolve without network: agents to fixed versions, any image to one digest.
func fakeDeps() Deps {
	return Deps{HacVersion: "v0.1.0", Resolvers: lock.Resolvers{
		Versions: func(pkg string) ([]string, error) {
			if failVersions {
				return nil, fmt.Errorf("registry unreachable")
			}
			return []string{"0.9.1", "2.3.0"}, nil
		},
		Digest: func(string) (string, error) { return "sha256:" + strings.Repeat("a", 64), nil },
		Git:    func(string, string) (string, string, error) { return "", "", fmt.Errorf("no git in tests") },
		// Image answers every ctx-<hex> tag with a matching two-platform image when fakeImages is set.
		Image: func(ref string) (lock.ImageInfo, error) {
			_, tag, _ := strings.Cut(ref[strings.LastIndex(ref, "/"):], ":")
			if !fakeImages || !strings.HasPrefix(tag, "ctx-") {
				return lock.ImageInfo{}, lock.ErrImageNotFound
			}
			return lock.ImageInfo{Digest: "sha256:" + strings.Repeat("b", 64), Platforms: lock.BasePlatforms,
				Labels: map[string]string{lock.ContextLabel: "sha256:" + strings.TrimPrefix(tag, "ctx-")}}, nil
		},
		Package: func(p spec.Package) (string, map[string][]byte, error) {
			return "1.4.2", map[string][]byte{"package.json": []byte("{}\n"), "package-lock.json": []byte("{\"lockfileVersion\":3}\n")}, nil
		},
	}}
}

var failVersions bool

// fakeImages makes the fake registry answer base-image tags.
var fakeImages bool

func run(args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := RunWith(args, &o, &e, fakeDeps())
	return code, o.String(), e.String()
}

func locked(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := repo(t, files)
	if code, out, e := run("-C", dir, "lock"); code != 0 {
		t.Fatalf("lock: code=%d out=%s err=%s", code, out, e)
	}
	return dir
}

func TestValidateOK(t *testing.T) {
	dir := locked(t, map[string]string{"harness.yaml": okYAML})
	code, out, errOut := run("-C", dir, "validate")
	if code != 0 || out != "" {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestValidateViolations(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML, "harness.local.yaml": "version: 1\nnetwork: { egress: [evil.com] }\n"})
	code, out, _ := run("-C", dir, "validate")
	if code != 1 || !strings.Contains(out, "local.egress") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestValidateParseError(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": "version: 1\nbogus: true\n"})
	if code, _, _ := run("-C", dir, "validate"); code != 2 {
		t.Fatalf("code=%d", code)
	}
}

func TestRenderWritesFiles(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML})
	out := filepath.Join(t.TempDir(), "r")
	if code, _, e := run("-C", dir, "render", "--out", out); code != 0 {
		t.Fatalf("code=%d err=%s", code, e)
	}
	for _, p := range []string{"claude-code/etc/claude-code/managed-settings.json", "codex/etc/codex/config.toml", "snapshot.json"} {
		if _, err := os.Stat(filepath.Join(out, p)); err != nil {
			t.Error(err)
		}
	}
}

func TestPlanAgainstSelf(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML})
	if code, _, e := run("-C", dir, "render"); code != 0 {
		t.Fatalf("render: %s", e)
	}
	code, out, e := run("-C", dir, "plan")
	if code != 0 || !strings.HasPrefix(out, "No changes.\n") {
		t.Fatalf("code=%d out=%q err=%q", code, out, e)
	}
	code, out, _ = run("-C", t.TempDir(), "plan")
	if code != 2 {
		t.Fatalf("plan without harness.yaml: code=%d out=%q", code, out)
	}
}

func TestPlanShowsChanges(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML})
	code, out, _ := run("-C", dir, "plan")
	if code != 0 || !strings.Contains(out, "+ allow:Bash(npm test)") || !strings.Contains(out, "+ egress:mcp:github:api.github.com") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	code, out, _ = run("-C", dir, "plan", "--json")
	if code != 0 || !strings.Contains(out, `"changes"`) {
		t.Fatalf("json: code=%d out=%s", code, out)
	}
}

func TestInitCreatesGuards(t *testing.T) {
	dir := t.TempDir()
	if code, _, e := run("-C", dir, "init"); code != 0 {
		t.Fatalf("init: %s", e)
	}
	for _, p := range []string{"harness.yaml", "harness/rules/.keep", ".claude/settings.json", ".codex/hooks.json"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Error(err)
		}
	}
	gi, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if !strings.Contains(string(gi), ".hac/") || !strings.Contains(string(gi), "harness.local.yaml") {
		t.Fatalf(".gitignore = %q", gi)
	}
	if code, out, e := run("-C", dir, "lock"); code != 0 {
		t.Fatalf("lock after init: %d %s %s", code, out, e)
	}
	if code, out, _ := run("-C", dir, "validate"); code != 0 {
		t.Fatalf("validate after init: %d %s", code, out)
	}
	if code, _, _ := run("-C", dir, "init"); code != 2 {
		t.Fatalf("second init: %d", code)
	}
}

func TestRenderOutDoesNotWipeForeignDir(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML})
	out := t.TempDir()
	keep := filepath.Join(out, "important", "file")
	_ = os.MkdirAll(filepath.Dir(keep), 0o755)
	_ = os.WriteFile(keep, []byte("x"), 0o644)
	if code, _, _ := run("-C", dir, "render", "--out", out); code != 2 {
		t.Fatalf("render into foreign dir: code=%d", code)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("foreign file deleted")
	}
}

func TestSymlinkOutsideRepoRejected(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outside, []byte("host secret"), 0o644)
	dir := repo(t, map[string]string{"harness.yaml": okYAML + "instructions: [AGENTS.md]\n"})
	if err := os.Symlink(outside, filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Skip(err)
	}
	if code, _, _ := run("-C", dir, "validate"); code != 2 {
		t.Fatalf("code=%d", code)
	}
}

func TestLockCreatesFile(t *testing.T) {
	dir := locked(t, map[string]string{"harness.yaml": okYAML})
	first, err := os.ReadFile(filepath.Join(dir, "harness.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run("-C", dir, "lock"); code != 0 {
		t.Fatal("second lock failed")
	}
	second, _ := os.ReadFile(filepath.Join(dir, "harness.lock"))
	if !bytes.Equal(first, second) {
		t.Fatal("lock not idempotent")
	}
}

func TestLockWritesPackageLockfiles(t *testing.T) {
	dir := locked(t, map[string]string{"harness.yaml": strings.Replace(okYAML, "mcp:\n", "mcp:\n  gh: { package: \"npm:x@^1\", network: [] }\n", 1)})
	b, err := os.ReadFile(filepath.Join(dir, "harness", "locks", "mcp-gh", "package-lock.json"))
	if err != nil || string(b) != "{\"lockfileVersion\":3}\n" {
		t.Fatalf("lockfile %q %v", b, err)
	}
	if code, out, _ := run("-C", dir, "validate"); code != 0 {
		t.Fatalf("validate after lock: %d %s", code, out)
	}
}

func TestValidateWithoutLock(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML})
	code, out, _ := run("-C", dir, "validate")
	if code != 1 || !strings.Contains(out, "lock.absent") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestValidateHashMismatch(t *testing.T) {
	dir := locked(t, map[string]string{
		"harness.yaml":       okYAML + "hooks:\n  pre_tool: [{ match: Bash, run: harness/hooks/h.sh }]\n",
		"harness/hooks/h.sh": "#!/bin/sh\n",
	})
	_ = os.WriteFile(filepath.Join(dir, "harness/hooks/h.sh"), []byte("#!/bin/sh\nevil\n"), 0o644)
	code, out, _ := run("-C", dir, "validate")
	if code != 1 || !strings.Contains(out, "lock.hash-mismatch") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestLockNoMatchingVersion(t *testing.T) {
	dir := locked(t, map[string]string{"harness.yaml": okYAML})
	before, _ := os.ReadFile(filepath.Join(dir, "harness.lock"))
	y, _ := os.ReadFile(filepath.Join(dir, "harness.yaml"))
	_ = os.WriteFile(filepath.Join(dir, "harness.yaml"), bytes.Replace(y, []byte(`codex: { version: "0.x" }`), []byte(`codex: { version: "99.x" }`), 1), 0o644)
	code, _, e := run("-C", dir, "lock")
	if code != 2 || !strings.Contains(e, "99.x") {
		t.Fatalf("code=%d err=%q", code, e)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "harness.lock"))
	if !bytes.Equal(before, after) {
		t.Fatal("lock changed on failure")
	}
}

func TestLockResolverDown(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML, "harness.lock": "keep"})
	failVersions = true
	defer func() { failVersions = false }()
	code, _, _ := run("-C", dir, "lock", "--upgrade")
	if code != 2 {
		t.Fatalf("code=%d", code)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "harness.lock")); string(b) != "keep" {
		t.Fatal("lock file touched")
	}
}

func TestPlanShowsPins(t *testing.T) {
	dir := locked(t, map[string]string{"harness.yaml": okYAML})
	empty := filepath.Join(t.TempDir(), "s.json")
	_ = os.WriteFile(empty, []byte("{}"), 0o644)
	code, out, _ := run("-C", dir, "plan", "--against", empty)
	if code != 0 || !strings.Contains(out, "+ pin:agent:codex = @openai/codex@0.9.1") {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestValidateCorruptLock(t *testing.T) {
	dir := repo(t, map[string]string{"harness.yaml": okYAML, "harness.lock": "{not json"})
	if code, _, _ := run("-C", dir, "validate"); code != 2 {
		t.Fatalf("code=%d", code)
	}
}

func TestVersion(t *testing.T) {
	code, out, _ := run("version")
	if code != 0 || !strings.Contains(out, "hac dev") || !strings.Contains(out, "runtime image: hac-runtime:dev") {
		t.Errorf("version: %d %q", code, out)
	}
}

func gitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := repo(t, files)
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=Dev", "-c", "user.email=dev@example.com", "commit", "-q", "--no-verify", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

const runtimeYAML = "version: 1\nagents:\n  claude-code: { version: \"2.x\" }\nruntime: { base: harness/runtime/Dockerfile, image: ghcr.io/acme/app/hac-base }\n"

func TestLockRuntimeContext(t *testing.T) {
	dir := gitRepo(t, map[string]string{"harness.yaml": runtimeYAML, "harness/runtime/Dockerfile": "FROM debian\n"})
	code, out, e := run("-C", dir, "lock")
	if code != 0 || !strings.Contains(e, "not built yet") {
		t.Fatalf("lock: %d %s %s", code, out, e)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "harness.lock"))
	if !strings.Contains(string(b), `"context": "sha256:`) || !strings.Contains(string(b), `"image": "ghcr.io/acme/app/hac-base"`) {
		t.Fatalf("lock: %s", b)
	}
	if code, out, _ := run("-C", dir, "validate"); code != 0 {
		t.Fatalf("validate: %s", out)
	}
	os.WriteFile(filepath.Join(dir, "harness/runtime/Dockerfile"), []byte("FROM other\n"), 0o644)
	exec.Command("git", "-C", dir, "add", "-A").Run()
	if code, out, _ := run("-C", dir, "validate"); code != 1 || !strings.Contains(out, "build context changed") {
		t.Fatalf("validate after change: %d %s", code, out)
	}
}

func TestLockRefusesDirtyContext(t *testing.T) {
	dir := gitRepo(t, map[string]string{"harness.yaml": runtimeYAML, "harness/runtime/Dockerfile": "FROM debian\n"})
	os.WriteFile(filepath.Join(dir, "harness/runtime/Dockerfile"), []byte("FROM other\n"), 0o644)
	code, out, e := run("-C", dir, "lock")
	if code == 0 || !strings.Contains(out+e, "commit or stage the changes in harness/runtime") {
		t.Fatalf("lock: %d %s %s", code, out, e)
	}
}

func TestLockOnlyRuntime(t *testing.T) {
	dir := gitRepo(t, map[string]string{"harness.yaml": runtimeYAML, "harness/runtime/Dockerfile": "FROM debian\n"})
	if code, _, e := run("-C", dir, "lock", "--only", "runtime"); code == 0 || !strings.Contains(e, "run hac lock first") {
		t.Fatalf("only without lock: %d %s", code, e)
	}
	run("-C", dir, "lock")
	if code, _, e := run("-C", dir, "lock", "--only", "runtime"); code != 0 {
		t.Fatalf("only runtime: %s", e)
	}
}
