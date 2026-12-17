package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/attest"
	"github.com/ArtemyKessler/harness-as-a-code/internal/basectx"
	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/ghci"
	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	"github.com/ArtemyKessler/harness-as-a-code/internal/plan"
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
	var file string
	cc := &cobra.Command{
		Use: "comment --file <plan.md>", Short: "Post or update the plan comment on the pull request (GitHub Actions)", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error { return ciComment(c.Context(), d, file, stdout, stderr) },
	}
	cc.Flags().StringVar(&file, "file", "", "report written by hac ci plan")
	_ = cc.MarkFlagRequired("file")
	group.AddCommand(cc)
	var platforms string
	var push bool
	bc := &cobra.Command{
		Use: "build-base", Short: "Build (and push) the runtime.base image under its build-context tag", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return ciBuildBase(c.Context(), *dir, d, platforms, push, stdout, stderr)
		},
	}
	bc.Flags().StringVar(&platforms, "platforms", strings.Join(lock.BasePlatforms, ","), "target platforms")
	bc.Flags().BoolVar(&push, "push", false, "push the image to runtime.image")
	group.AddCommand(bc)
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
		vs = append(vs, checkBaseImage(ctx, d, dir, r.Team.Runtime, l.Images["runtime"])...)
	}
	codeownersHintIfMissing(dir, stdout)
	if err := report(stdout, vs); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "hac ci check: ok")
	return nil
}

// checkBaseImage verifies the locked base image in the registry (CI design §4.1, item 5).
func checkBaseImage(ctx context.Context, d Deps, dir string, rt spec.Runtime, pin lock.ImagePin) []spec.Violation {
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
		add("image.tag", fmt.Sprintf("%s is %s, harness.lock has %s: the tag was pushed again; if the new image is yours, run hac lock --only runtime --upgrade and commit harness.lock", tag, info.Digest, pin.Digest))
		return vs
	}
	for _, p := range lock.RequiredPlatforms() {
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
		repo := attestRepo(d, dir)
		switch {
		case d.Attest == nil:
			add("image.attest", "attestation check unavailable")
		case repo == "":
			add("image.attest", "cannot tell which repository must sign the attestation: set GITHUB_REPOSITORY or a github.com origin remote")
		default:
			if err := d.Attest(ctx, pin.Image+"@"+pin.Digest, repo); err != nil {
				add("image.attest", err.Error())
			}
		}
	}
	return vs
}

// attestRepo is the owner/repo whose hac.yml workflow must sign the base image: the CI's
// repository, else the github.com origin remote.
func attestRepo(d Deps, dir string) string {
	if r := d.env("GITHUB_REPOSITORY"); r != "" {
		return r
	}
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return attest.RepoFromRemote(strings.TrimSpace(string(out)))
}

func codeownersHintIfMissing(dir string, stdout io.Writer) {
	for _, p := range []string{"CODEOWNERS", ".github/CODEOWNERS", "docs/CODEOWNERS"} {
		if b, err := os.ReadFile(filepath.Join(dir, p)); err == nil && bytes.Contains(b, []byte("harness.yaml")) {
			return
		}
	}
	fmt.Fprint(stdout, "hint: CODEOWNERS does not cover the harness. "+codeownersHint)
}

func ciComment(ctx context.Context, d Deps, file string, stdout, stderr io.Writer) error {
	body, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if p := d.env("GITHUB_STEP_SUMMARY"); p != "" {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, err = f.Write(append(body, '\n'))
		f.Close()
		if err != nil {
			return err
		}
	}
	c, pr, err := ghci.FromEnv(d.env)
	if err != nil {
		return err
	}
	if pr == 0 {
		fmt.Fprintln(stdout, "hac: not a pull request; the report is in the job summary")
		return nil
	}
	create := !bytes.Contains(body, []byte(plan.NoChangesLine))
	err = c.UpsertComment(ctx, pr, plan.Marker, string(body), create)
	if errors.Is(err, ghci.ErrForbidden) {
		fmt.Fprintln(stderr, "hac: cannot comment (read-only token, e.g. a fork PR); the report is in the job summary")
		return nil
	}
	return err
}

func ciBuildBase(ctx context.Context, dir string, d Deps, platforms string, push bool, stdout, stderr io.Writer) error {
	r, _, vs, err := resolve(dir)
	if err != nil {
		return err
	}
	if err := report(stdout, vs); err != nil {
		return err
	}
	rt := r.Team.Runtime
	if rt.Base == "" {
		fmt.Fprintln(stdout, "no runtime.base declared; nothing to build")
		return nil
	}
	c, err := basectx.Load(dir, path.Clean(rt.Base), basectx.Index)
	if err != nil {
		return fmt.Errorf("runtime.base: %w", err)
	}
	hash := c.Hash()
	tag := lock.BaseTag(rt.Image, hash)
	output := func(digest string) error {
		p := d.env("GITHUB_OUTPUT")
		if p == "" {
			return nil
		}
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = fmt.Fprintf(f, "digest=%s\nimage=%s\nname=%s\n", digest, tag, rt.Image)
		return err
	}
	if d.Resolvers.Image != nil {
		if info, err := d.Resolvers.Image(tag); err == nil && lock.CheckImage(info, hash) == nil {
			fmt.Fprintf(stdout, "base image ctx-%s already built (%s)\n", strings.TrimPrefix(hash, "sha256:")[:8], info.Digest)
			return output(info.Digest)
		} else if err != nil && !errors.Is(err, lock.ErrImageNotFound) && !errors.Is(err, lock.ErrImageNoAccess) {
			return err
		}
	}
	if platforms != strings.Join(lock.BasePlatforms, ",") {
		fmt.Fprintln(stderr, "warning: building only "+platforms)
	}
	repo := d.env("GITHUB_REPOSITORY")
	if repo == "" {
		repo = "local"
	}
	server := d.env("GITHUB_SERVER_URL")
	args := []string{"buildx", "build", "--platform", platforms, "-f", c.Dockerfile, "-t", tag,
		"--label", lock.ContextLabel + "=" + hash, "--label", "dev.hac.repo=" + repo,
		"--label", "dev.hac.commit=" + d.env("GITHUB_SHA")}
	if server != "" && repo != "local" {
		args = append(args, "--label", "dev.hac.run="+server+"/"+repo+"/actions/runs/"+d.env("GITHUB_RUN_ID"),
			"--label", "org.opencontainers.image.source="+server+"/"+repo)
	}
	if push {
		args = append(args, "--push")
	}
	args = append(args, "-")
	pipeR, pipeW := io.Pipe()
	go func() { pipeW.CloseWithError(c.WriteTar(pipeW)) }()
	err = d.Docker.Run(ctx, docker.IO{Stdin: pipeR, Stdout: stderr, Stderr: stderr}, args...)
	pipeR.Close()
	if err != nil {
		return fmt.Errorf("build %s: %w", tag, err)
	}
	if !push {
		fmt.Fprintf(stdout, "built %s (not pushed)\n", tag)
		return nil
	}
	info, err := d.Resolvers.Image(tag)
	if err != nil {
		return fmt.Errorf("pushed %s but cannot read it back: %w", tag, err)
	}
	fmt.Fprintf(stdout, "pushed %s (%s)\n", tag, info.Digest)
	return output(info.Digest)
}
