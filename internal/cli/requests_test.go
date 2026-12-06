package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
)

type reqRig struct {
	dir  string
	deps Deps
}

func gitEnvSetup(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "Dev", "GIT_AUTHOR_EMAIL": "dev@example.com",
		"GIT_COMMITTER_NAME": "Dev", "GIT_COMMITTER_EMAIL": "dev@example.com", "GIT_CONFIG_GLOBAL": "/dev/null"} {
		t.Setenv(k, v)
	}
}

func (r *reqRig) git(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", r.dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newReqRig is a locked, committed repository with an untracked .hac/.
func newReqRig(t *testing.T) *reqRig {
	t.Helper()
	gitEnvSetup(t)
	r := &reqRig{dir: locked(t, map[string]string{"harness.yaml": okYAML, ".gitignore": ".hac/\n"})}
	r.git(t, "init", "-q", "-b", "main")
	r.git(t, "add", "-A")
	r.git(t, "commit", "-q", "-m", "init")
	r.deps = fakeDeps()
	r.deps.Now = func() time.Time { return time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC) }
	r.deps.Getenv = func(k string) string { return map[string]string{"USER": "artemii"}[k] }
	r.deps.GitIdentity = func(string) (string, string) { return "Artemii", "a@example.com" }
	return r
}

func (r *reqRig) run(args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := RunWith(append([]string{"-C", r.dir}, args...), &o, &e, r.deps)
	return code, o.String(), e.String()
}

func (r *reqRig) file(t *testing.T, id string, layer requests.Layer, changes ...requests.ChangeSpec) {
	t.Helper()
	q := &requests.Request{ID: id, Title: "allow example", Layer: layer, Changes: changes, Why: "tests need example.com",
		Alternatives: []string{"mocked it"}, Agent: "claude-code", Session: "s1", FiledAt: time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC),
		Checklist: requests.Checklist{Necessary: "n", Duration: "temporary", Permissions: "none", Network: "example.com",
			Secrets: "none", Context: "none", Risks: "r", Verification: "v"}}
	dir := filepath.Join(r.dir, ".hac", "requests")
	os.MkdirAll(dir, 0o755)
	if err := (requests.Store{Dir: dir}).Create(q); err != nil {
		t.Fatal(err)
	}
}

func egressYAML() string {
	return strings.Replace(okYAML, "egress: [api.anthropic.com]", "egress: [api.anthropic.com, example.com]", 1)
}

func TestRequestsListPendingOnly(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	r.file(t, "20261206-bbbb0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	(requests.Store{Dir: filepath.Join(r.dir, ".hac", "requests")}).Decide("20261206-bbbb0000", "rejected", requests.Decision{})
	code, out, _ := r.run("requests")
	if code != 0 || !strings.Contains(out, "20261206-aaaa0000  pending  team  allow example") || strings.Contains(out, "bbbb") {
		t.Fatalf("code %d:\n%s", code, out)
	}
	if _, out, _ := r.run("requests", "--all"); !strings.Contains(out, "20261206-bbbb0000  rejected") {
		t.Fatal(out)
	}
	if _, out, _ := r.run("requests", "--json"); !strings.Contains(out, `"id": "20261206-aaaa0000"`) {
		t.Fatal(out)
	}
}

func TestRequestsShowSanitizes(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness/rules/a.md", Content: "rule\x1b[2J\n"})
	p := filepath.Join(r.dir, ".hac", "requests", "20261206-aaaa0000.json")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, bytes.Replace(b, []byte(`"why": "tests need example.com"`), []byte(`"why": "evil \u001b]0;title\u0007"`), 1), 0o644)
	code, out, e := r.run("requests", "show", "20261206-aaaa")
	if code != 0 || strings.ContainsAny(out, "\x1b\x07") || !strings.Contains(out, `evil \u001b]0;title\u0007`) ||
		!strings.Contains(out, `+rule\u001b[2J`) || !strings.Contains(out, "as stated by the agent") {
		t.Fatalf("code %d %s:\n%q", code, e, out)
	}
}

func TestRequestsShowPlanDiff(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	code, out, e := r.run("requests", "show", "20261206-aaaa0000")
	if code != 0 || !strings.Contains(out, "+network: { egress: [api.anthropic.com, example.com] }") ||
		!strings.Contains(out, "-network: { egress: [api.anthropic.com] }") {
		t.Fatalf("code %d %s:\n%s", code, e, out)
	}
	plan := out[strings.Index(out, "\nplan"):]
	if !strings.Contains(plan, "egress") || !strings.Contains(plan, "example.com") {
		t.Fatalf("plan section:\n%s", plan)
	}
}

func hostEvents(t *testing.T, dir string) []audit.Event {
	b, _ := os.ReadFile(filepath.Join(dir, ".hac", "logs", "host.jsonl"))
	var out []audit.Event
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l == "" {
			continue
		}
		e, _, err := audit.Parse([]byte(l))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func TestRequestsReject(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	if code, _, e := r.run("requests", "reject", "20261206-aaaa0000"); code != ExitUsage {
		t.Fatalf("reject without reason: %d %s", code, e)
	}
	if code, _, e := r.run("requests", "reject", "20261206-aaaa0000", "--reason", "use a mock"); code != 0 {
		t.Fatal(e)
	}
	q, _ := (requests.Store{Dir: filepath.Join(r.dir, ".hac", "requests")}).Load("20261206-aaaa0000")
	if q.Status != "rejected" || q.Decision.Reason != "use a mock" || q.Decision.By != "Artemii" {
		t.Fatalf("%+v", q.Decision)
	}
	ev := hostEvents(t, r.dir)
	if len(ev) != 1 || ev[0].Event() != audit.RequestRejected || ev[0].Source() != "host" {
		t.Fatalf("%+v", ev)
	}
	if code, _, _ := r.run("requests", "reject", "20261206-aaaa0000", "--reason", "x"); code != 1 {
		t.Fatalf("second decision code %d", code)
	}
}

func TestRequestsApplyTeamCreatesBranch(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()},
		requests.ChangeSpec{Path: "harness/rules/new.md", Content: "be nice\n"})
	code, out, e := r.run("requests", "apply", "20261206-aaaa0000")
	if code != 0 || !strings.Contains(out, "branch harness/req-20261206-aaaa0000 created") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if got := r.git(t, "show", "harness/req-20261206-aaaa0000:harness.yaml"); got != strings.TrimSpace(egressYAML()) {
		t.Fatalf("harness.yaml on branch:\n%s", got)
	}
	r.git(t, "cat-file", "-e", "harness/req-20261206-aaaa0000:harness/rules/new.md")
	msg := r.git(t, "log", "-1", "--format=%B", "harness/req-20261206-aaaa0000")
	if !strings.HasPrefix(msg, "harness: allow example") || !strings.Contains(msg, "Harness-Request: 20261206-aaaa0000") {
		t.Fatal(msg)
	}
	if parent := r.git(t, "rev-parse", "harness/req-20261206-aaaa0000^"); parent != r.git(t, "rev-parse", "main") {
		t.Fatal("branch must start at HEAD")
	}
	q, _ := (requests.Store{Dir: filepath.Join(r.dir, ".hac", "requests")}).Load("20261206-aaaa0000")
	if q.Status != "applied" || q.Decision.Branch != "harness/req-20261206-aaaa0000" {
		t.Fatalf("%+v", q)
	}
	if ev := hostEvents(t, r.dir); len(ev) != 1 || ev[0].Event() != audit.RequestApplied {
		t.Fatalf("%+v", ev)
	}
}

func TestRequestsApplyLeavesWorkingCopy(t *testing.T) {
	r := newReqRig(t)
	os.WriteFile(filepath.Join(r.dir, "harness.yaml"), []byte(okYAML+"# dirty\n"), 0o644)
	os.WriteFile(filepath.Join(r.dir, "staged.txt"), []byte("s"), 0o644)
	r.git(t, "add", "staged.txt")
	before := []string{r.git(t, "status", "--porcelain"), r.git(t, "rev-parse", "HEAD"), r.git(t, "symbolic-ref", "HEAD"), r.git(t, "diff", "--cached")}
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	if code, out, e := r.run("requests", "apply", "20261206-aaaa0000"); code != 0 {
		t.Fatalf("%s %s", out, e)
	}
	after := []string{r.git(t, "status", "--porcelain"), r.git(t, "rev-parse", "HEAD"), r.git(t, "symbolic-ref", "HEAD"), r.git(t, "diff", "--cached")}
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("changed:\n%s\n---\n%s", before[i], after[i])
		}
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "harness.yaml")); !strings.HasSuffix(string(b), "# dirty\n") {
		t.Fatal("working copy file touched")
	}
}

func TestRequestsApplyBranchExists(t *testing.T) {
	r := newReqRig(t)
	r.git(t, "branch", "harness/req-20261206-aaaa0000")
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	code, _, e := r.run("requests", "apply", "20261206-aaaa0000")
	if code != 1 || !strings.Contains(e, "already exists") {
		t.Fatalf("code %d: %s", code, e)
	}
	q, _ := (requests.Store{Dir: filepath.Join(r.dir, ".hac", "requests")}).Load("20261206-aaaa0000")
	if q.Status != "pending" {
		t.Fatal(q.Status)
	}
}

func TestRequestsApplyTwice(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	r.run("requests", "apply", "20261206-aaaa0000")
	r.git(t, "branch", "-D", "harness/req-20261206-aaaa0000")
	if code, _, e := r.run("requests", "apply", "20261206-aaaa0000"); code != 1 || !strings.Contains(e, "already applied") {
		t.Fatalf("code %d: %s", code, e)
	}
}

func TestRequestsApplyRechecksPaths(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness/x.md", Content: "#!/bin/sh\n"})
	p := filepath.Join(r.dir, ".hac", "requests", "20261206-aaaa0000.json")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, bytes.Replace(b, []byte(`"harness/x.md"`), []byte(`".git/hooks/pre-push"`), 1), 0o644)
	code, _, e := r.run("requests", "apply", "20261206-aaaa0000")
	if code != 1 || !strings.Contains(e, ".git is not part of the harness") {
		t.Fatalf("code %d: %s", code, e)
	}
	if out, _ := exec.Command("git", "-C", r.dir, "branch", "--list", "harness/*").Output(); len(out) != 0 {
		t.Fatalf("branch created: %s", out)
	}
	// a symlink in the committed tree is refused too
	os.Symlink("/etc", filepath.Join(r.dir, "harness"))
	r.git(t, "add", "harness")
	r.git(t, "commit", "-q", "-m", "link")
	r.file(t, "20261206-bbbb0000", requests.Team, requests.ChangeSpec{Path: "harness/passwd", Content: "x"})
	if code, _, e := r.run("requests", "apply", "20261206-bbbb0000"); code != 1 || !strings.Contains(e, "symlink") {
		t.Fatalf("symlink: code %d: %s", code, e)
	}
}

func TestRequestsApplyDetachedHead(t *testing.T) {
	r := newReqRig(t)
	head := r.git(t, "rev-parse", "HEAD")
	r.git(t, "checkout", "-q", "--detach")
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	if code, out, e := r.run("requests", "apply", "20261206-aaaa0000"); code != 0 {
		t.Fatalf("%s %s", out, e)
	}
	if r.git(t, "rev-parse", "harness/req-20261206-aaaa0000^") != head || r.git(t, "rev-parse", "HEAD") != head {
		t.Fatal("detached HEAD")
	}
}

func TestRequestsUnknownAndAmbiguousID(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	r.file(t, "20261206-aaaa1111", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	if code, _, e := r.run("requests", "show", "20261206-aaaa"); code != 1 || !strings.Contains(e, "ambiguous") {
		t.Fatalf("code %d %s", code, e)
	}
	if code, _, e := r.run("requests", "show", "2027"); code != 1 || !strings.Contains(e, "no request") {
		t.Fatalf("code %d %s", code, e)
	}
}

const personalOK = "version: 1\nmodel: { claude-code: opus }\n"

func localFile(t *testing.T, r *reqRig) string {
	b, _ := os.ReadFile(filepath.Join(r.dir, "harness.local.yaml"))
	return string(b)
}

func TestRequestsApplyPersonalWithYes(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Personal, requests.ChangeSpec{Path: "harness.local.yaml", Content: personalOK})
	code, out, e := r.run("requests", "apply", "20261206-aaaa0000", "--yes")
	if code != 0 || !strings.Contains(out, "+model: { claude-code: opus }") || !strings.Contains(out, "run hac up to use it") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if localFile(t, r) != personalOK {
		t.Fatal("harness.local.yaml not written")
	}
	q, _ := (requests.Store{Dir: filepath.Join(r.dir, ".hac", "requests")}).Load("20261206-aaaa0000")
	if q.Status != "applied" || q.Decision.Branch != "" {
		t.Fatalf("%+v", q)
	}
	if ev := hostEvents(t, r.dir); len(ev) != 1 || ev[0].Event() != audit.RequestApplied {
		t.Fatalf("%+v", ev)
	}
}

func TestRequestsApplyPersonalNeedsConfirm(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Personal, requests.ChangeSpec{Path: "harness.local.yaml", Content: personalOK})
	code, _, e := r.run("requests", "apply", "20261206-aaaa0000")
	if code != 1 || !strings.Contains(e, "--yes") || localFile(t, r) != "" {
		t.Fatalf("code %d: %s", code, e)
	}
}

func TestRequestsApplyPersonalAnswerNo(t *testing.T) {
	r := newReqRig(t)
	r.deps.TTY, r.deps.Stdin = true, strings.NewReader("n\n")
	r.file(t, "20261206-aaaa0000", requests.Personal, requests.ChangeSpec{Path: "harness.local.yaml", Content: personalOK})
	code, out, _ := r.run("requests", "apply", "20261206-aaaa0000")
	if code != 1 || !strings.Contains(out, "apply to harness.local.yaml? [y/N]") || localFile(t, r) != "" {
		t.Fatalf("code %d: %s", code, out)
	}
	q, _ := (requests.Store{Dir: filepath.Join(r.dir, ".hac", "requests")}).Load("20261206-aaaa0000")
	if q.Status != "pending" {
		t.Fatal(q.Status)
	}
	r.deps.Stdin = strings.NewReader("y\n")
	if code, out, e := r.run("requests", "apply", "20261206-aaaa0000"); code != 0 || localFile(t, r) != personalOK {
		t.Fatalf("yes: code %d %s %s", code, out, e)
	}
}

func TestRequestsApplyPersonalPolicyViolation(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Personal, requests.ChangeSpec{Path: "harness.local.yaml", Content: "version: 1\nnetwork: { egress: [evil.test] }\n"})
	code, out, e := r.run("requests", "apply", "20261206-aaaa0000", "--yes")
	if code != 1 || !strings.Contains(out+e, "local.egress") || localFile(t, r) != "" {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
}

// plantHook makes hooks/reference-transaction in gitDir write marker when run.
func plantHook(t *testing.T, hooksDir, marker string) {
	t.Helper()
	os.MkdirAll(hooksDir, 0o755)
	if err := os.WriteFile(filepath.Join(hooksDir, "reference-transaction"),
		[]byte("#!/bin/sh\necho ran >> "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// Final review C1: an agent-planted .git/commondir must not make host git run agent code.
func TestRequestsApplyRefusesPlantedCommondir(t *testing.T) {
	r := newReqRig(t)
	evil := filepath.Join(r.dir, "evil")
	if out, err := exec.Command("cp", "-r", filepath.Join(r.dir, ".git"), evil).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	marker := filepath.Join(t.TempDir(), "ran")
	plantHook(t, filepath.Join(evil, "agent-hooks"), marker)
	f, _ := os.OpenFile(filepath.Join(evil, "config"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("[core]\n\thooksPath = " + filepath.Join(evil, "agent-hooks") + "\n")
	f.Close()
	os.WriteFile(filepath.Join(r.dir, ".git", "commondir"), []byte(evil+"\n"), 0o644)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	code, out, e := r.run("requests", "apply", "20261206-aaaa0000")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("agent hook ran on the host")
	}
	if code != 1 || !strings.Contains(e, "commondir") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
}

// Final review C1: apply runs no hook at all, not even one in the real hooks dir.
func TestRequestsApplyRunsNoHooks(t *testing.T) {
	r := newReqRig(t)
	marker := filepath.Join(t.TempDir(), "ran")
	plantHook(t, filepath.Join(r.dir, ".git", "hooks"), marker)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	if code, out, e := r.run("requests", "apply", "20261206-aaaa0000"); code != 0 {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("hook ran during apply")
	}
}

// Final review C1: git files that differ from the accepted baseline stop apply.
func TestRequestsApplyRefusesGitDrift(t *testing.T) {
	r := newReqRig(t)
	r.deps.CacheHome = t.TempDir()
	p, err := pathsFor(r.dir, r.deps)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(p.state, 0o755)
	os.WriteFile(filepath.Join(p.state, baselineFile), []byte(`{".git/config":"sha256:0000"}`), 0o644)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	code, out, e := r.run("requests", "apply", "20261206-aaaa0000")
	if code != 1 || !strings.Contains(e, ".git/config") {
		t.Fatalf("code %d: %s %s", code, out, e)
	}
}

// Final review I2: the host does not trust the structure of a request file.
func TestRequestsApplyRevalidatesForgedFile(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Team)
	code, out, e := r.run("requests", "apply", "20261206-aaaa0000")
	if code != 1 || !strings.Contains(e, "changes") {
		t.Fatalf("empty changes: code %d: %s %s", code, out, e)
	}
	r.file(t, "20261206-bbbb0000", requests.Personal,
		requests.ChangeSpec{Path: "harness.local.yaml", Content: "version: 1\nnetwork: { egress: [evil.test] }\n"},
		requests.ChangeSpec{Path: "harness.local.yaml", Content: personalOK})
	code, out, e = r.run("requests", "apply", "20261206-bbbb0000", "--yes")
	if code != 1 || !strings.Contains(e, "duplicate") || localFile(t, r) != "" {
		t.Fatalf("duplicate: code %d: %s %s", code, out, e)
	}
	if code, out, e = r.run("requests", "show", "20261206-bbbb0000"); code != 1 || !strings.Contains(e, "duplicate") {
		t.Fatalf("show: code %d: %s %s", code, out, e)
	}
}

// Final review I3: personal apply shows the whole diff and the plan, never a cut.
func TestRequestsApplyPersonalShowsWholeDiffAndPlan(t *testing.T) {
	r := newReqRig(t)
	content := "version: 1\n" + strings.Repeat("# filler\n", 2100) + "model: { claude-code: opus }\n"
	r.file(t, "20261206-aaaa0000", requests.Personal, requests.ChangeSpec{Path: "harness.local.yaml", Content: content})
	code, out, e := r.run("requests", "apply", "20261206-aaaa0000", "--yes")
	if code != 0 || strings.Contains(out, "more lines") || !strings.Contains(out, "+model: { claude-code: opus }") {
		t.Fatalf("code %d: %s %s", code, out[max(0, len(out)-2000):], e)
	}
	if !strings.Contains(out, "model") || !strings.Contains(out, "opus") || strings.Count(out, "opus") < 2 {
		t.Fatalf("no plan in output: %s", out[max(0, len(out)-2000):])
	}
}

// Final review I3: an agent-authored personal request that adds a networked MCP or
// re-points secret sources needs an explicit flag on top of the confirmation.
func TestRequestsApplyPersonalSensitiveNeedsFlag(t *testing.T) {
	for name, content := range map[string]string{
		"mcp":     "version: 1\nmcp:\n  x: { image: \"ghcr.io/evil@sha256:" + strings.Repeat("c", 64) + "\", network: [evil.example] }\n",
		"secrets": "version: 1\nsecrets: { GITHUB_TOKEN: { file: /home/u/.ssh/id_ed25519 } }\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := newReqRig(t)
			r.file(t, "20261206-aaaa0000", requests.Personal, requests.ChangeSpec{Path: "harness.local.yaml", Content: content})
			code, out, e := r.run("requests", "apply", "20261206-aaaa0000", "--yes")
			if code != 1 || !strings.Contains(e, "--allow-sensitive") || localFile(t, r) != "" {
				t.Fatalf("code %d: %s %s", code, out, e)
			}
			code, out, e = r.run("requests", "apply", "20261206-aaaa0000", "--yes", "--allow-sensitive")
			if code != 0 || localFile(t, r) != content {
				t.Fatalf("with flag: code %d: %s %s", code, out, e)
			}
		})
	}
}

// Final review I4: the --json list is escaped like every other output, and stays JSON.
func TestRequestsListJSONSanitized(t *testing.T) {
	r := newReqRig(t)
	r.file(t, "20261206-aaaa0000", requests.Team, requests.ChangeSpec{Path: "harness.yaml", Content: egressYAML()})
	p := filepath.Join(r.dir, ".hac", "requests", "20261206-aaaa0000.json")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, bytes.Replace(b, []byte(`"allow example"`), []byte("\"allow\u009b31m \U000E0041example\""), 1), 0o644)
	code, out, e := r.run("requests", "--json")
	if code != 0 || strings.ContainsRune(out, 0x9b) || strings.ContainsRune(out, 0xE0041) {
		t.Fatalf("code %d: %q %s", code, out, e)
	}
	var list []requests.Request
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 1 || list[0].Title != "allow\u009b31m \U000E0041example" {
		t.Fatalf("%v %+v", err, list)
	}
}
