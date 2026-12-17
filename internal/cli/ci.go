package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/attest"
	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// initGuardDoc is the SessionStart guard hook file hac init writes for both agents.
func initGuardDoc() []byte {
	guard := []map[string]any{{"hooks": []map[string]string{{"type": "command", "command": render.GuardCommand}}}}
	return render.JSON(map[string]any{"hooks": map[string]any{"SessionStart": guard}})
}

var guardFiles = []string{".claude/settings.json", ".codex/hooks.json"}

func (d Deps) env(k string) string {
	if d.Getenv == nil {
		return os.Getenv(k)
	}
	return d.Getenv(k)
}

func addCI(root *cobra.Command, dir *string, d Deps, stdout, stderr io.Writer) {
	group := &cobra.Command{Use: "ci", Short: "Checks and reports for CI (GitHub Actions)"}
	root.AddCommand(group)
	group.AddCommand(&cobra.Command{
		Use: "check", Short: "Fail on anything a harness PR must not merge with", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error { return ciCheck(c.Context(), *dir, d, stdout, stderr) },
	})
	addCIPlan(group, dir, d, stdout)
}

func ciCheck(ctx context.Context, dir string, d Deps, stdout, stderr io.Writer) error {
	var vs []spec.Violation
	add := func(rule, p, msg string) { vs = append(vs, spec.Violation{Rule: rule, Path: p, Msg: msg}) }

	if out, err := exec.Command("git", "-C", dir, "ls-files", "--", "harness.local.yaml").Output(); err == nil && len(bytes.TrimSpace(out)) > 0 {
		add("local.committed", "harness.local.yaml", "the personal layer is committed; remove it from git and add it to .gitignore")
	}
	r, fsys, rvs, err := resolve(dir)
	if err != nil {
		return err
	}
	vs = append(vs, rvs...)
	l, err := readLock(dir)
	if err != nil {
		return err
	}
	runtimeOK := false
	if l == nil {
		add("lock.absent", lock.FileName, "no harness.lock: run hac lock")
	} else {
		lvs, warns := lock.Verify(r, fsys, l, d.HacVersion)
		rtv, rtw := verifyRuntime(dir, r, l)
		vs = append(append(vs, lvs...), rtv...)
		runtimeOK = len(rtv) == 0
		for _, w := range append(warns, rtw...) {
			if !strings.Contains(w, "not built yet") { // reported below as lock.digest-missing
				fmt.Fprintln(stderr, "warning:", w)
			}
		}
	}
	want := initGuardDoc()
	for _, g := range guardFiles {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(g)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !bytes.Equal(bytes.TrimSpace(b), bytes.TrimSpace(want)) {
			add("guard.changed", g, "differs from what hac init writes (the hook that stops agents outside the sandbox); restore it")
		}
	}
	if l != nil && r.Team.Runtime.Base != "" && runtimeOK {
		vs = append(vs, checkBaseImage(ctx, d, r.Team.Runtime, l.Images["runtime"])...)
	}
	codeownersHintIfMissing(dir, stdout)
	if err := report(stdout, vs); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "hac ci check: ok")
	return nil
}

// checkBaseImage verifies the locked base image in the registry (CI design §4.1, item 5).
func checkBaseImage(ctx context.Context, d Deps, rt spec.Runtime, pin lock.ImagePin) []spec.Violation {
	var vs []spec.Violation
	add := func(rule, msg string) { vs = append(vs, spec.Violation{Rule: rule, Path: "runtime.image", Msg: msg}) }
	tag := lock.BaseTag(pin.Image, pin.Context)
	if pin.Digest == "" {
		add("lock.digest-missing", "the base image for this build context is not in harness.lock: wait for the CI job base-image, then run hac lock and commit harness.lock")
		return vs
	}
	if d.Resolvers.Image == nil {
		add("image.tag", "no registry access configured")
		return vs
	}
	info, err := d.Resolvers.Image(tag)
	switch {
	case errors.Is(err, lock.ErrImageNotFound):
		add("image.tag", tag+" does not exist in the registry")
		return vs
	case err != nil:
		add("image.tag", err.Error())
		return vs
	case info.Digest != pin.Digest:
		add("image.tag", fmt.Sprintf("%s is %s, harness.lock has %s", tag, info.Digest, pin.Digest))
		return vs
	}
	for _, p := range lock.BasePlatforms {
		if !slices.Contains(info.Platforms, p) {
			add("image.platform", "the base image has no "+p+" image")
		}
	}
	if got := info.Labels[lock.ContextLabel]; got != pin.Context {
		add("image.label", fmt.Sprintf("label %s is %q, expected %s", lock.ContextLabel, got, pin.Context))
	}
	if repo := d.env("GITHUB_REPOSITORY"); repo != "" && info.Labels["dev.hac.repo"] != repo {
		add("image.repo", fmt.Sprintf("label dev.hac.repo is %q, expected %s", info.Labels["dev.hac.repo"], repo))
	}
	if rt.Attest {
		owner, _ := attest.OwnerOf(rt.Image)
		if d.Attest == nil {
			add("image.attest", "attestation check unavailable")
		} else if err := d.Attest(ctx, pin.Image+"@"+pin.Digest, owner); err != nil {
			add("image.attest", err.Error())
		}
	}
	return vs
}

func codeownersHintIfMissing(dir string, stdout io.Writer) {
	for _, p := range []string{"CODEOWNERS", ".github/CODEOWNERS", "docs/CODEOWNERS"} {
		if b, err := os.ReadFile(filepath.Join(dir, p)); err == nil && bytes.Contains(b, []byte("harness.yaml")) {
			return
		}
	}
	fmt.Fprint(stdout, "hint: CODEOWNERS does not cover the harness. "+codeownersHint)
}
