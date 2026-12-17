package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
)

// ciActionPins are the third-party actions the generated workflow uses, pinned by commit
// (CI design §6.2). Update them together with a hac release.
var ciActionPins = map[string]string{
	"actions/checkout":                "3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1",
	"actions/cache":                   "55cc8345863c7cc4c66a329aec7e433d2d1c52a9 # v6.1.0",
	"actions/upload-artifact":         "cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2",
	"docker/setup-qemu-action":        "99012661954931238ded8c8b007157a8430204e1 # v4.4.0",
	"docker/setup-buildx-action":      "f87e5991a6d7451dcb8d9637bfbc97413f497069 # v4.4.1",
	"docker/login-action":             "8aa5831fb8d48d8f76594c7ddde61ae58019f550 # v4.8.0",
	"actions/attest-build-provenance": "4d101475d8b20a2381f78447822ac1eab6504dd8 # v4.2.2",
	"actions/create-github-app-token": "f418cff399f7aef4c2f0ad47e25ca7a6abbdd6fc # v3.4.0",
}

const workflowPath = ".github/workflows/hac.yml"

var workflowTmpl = template.Must(template.New("hac.yml").Funcs(template.FuncMap{
	"pin": func(a string) string { return a + "@" + ciActionPins[a] },
}).Parse(`# Harness CI, written by hac init --ci (hac {{.Version}}). Regenerate with hac init --ci --force.
# What it does: https://artemykessler.github.io/harness-as-a-code/guides/ci/
name: hac

on:
  pull_request:
  push:
    branches: [{{.Branch}}]

permissions: {}

concurrency:
  group: hac-${{"{{"}} github.ref {{"}}"}}
  cancel-in-progress: true

jobs:
  check:
    runs-on: ubuntu-latest
    permissions:
      contents: read
{{- if .Base}}
      packages: read
{{- end}}
{{- if .Attest}}
      attestations: read
{{- end}}
    steps:
      - uses: {{pin "actions/checkout"}}
        with:
          persist-credentials: false
      - uses: {{.SetupHac}}
{{- if .Base}}
      - uses: {{pin "docker/login-action"}}
        with:
          registry: {{.Registry}}
          username: ${{"{{"}} github.actor {{"}}"}}
          password: ${{"{{"}} secrets.GITHUB_TOKEN {{"}}"}}
{{- end}}
      - run: hac ci check
{{- if .Attest}}
        env:
          GH_TOKEN: ${{"{{"}} github.token {{"}}"}}
{{- end}}

  plan:
    if: github.event_name == 'pull_request'
    runs-on: ubuntu-latest
    permissions:
      contents: read
      pull-requests: write
    steps:
      - uses: {{pin "actions/checkout"}}
        with:
          persist-credentials: false
          fetch-depth: 0
      - uses: {{.SetupHac}}
      - run: hac ci plan --base "origin/$BASE_REF" --out "$RUNNER_TEMP/hac-plan.md" --full-out "$RUNNER_TEMP/hac-plan-full.md"
        env:
          BASE_REF: ${{"{{"}} github.base_ref {{"}}"}}
      - run: hac ci comment --file "$RUNNER_TEMP/hac-plan.md"
        env:
          GITHUB_TOKEN: ${{"{{"}} github.token {{"}}"}}
      - uses: {{pin "actions/upload-artifact"}}
        with:
          name: hac-plan
          path: ${{"{{"}} runner.temp {{"}}"}}/hac-plan-full.md
{{- if .Base}}

  base-image:
    # a fork PR's token cannot push packages; only this repository's branches build the base image
    if: github.event_name == 'push' || github.event.pull_request.head.repo.full_name == github.repository
    runs-on: ubuntu-latest
    permissions:
      contents: read
      packages: write
{{- if .Attest}}
      id-token: write
      attestations: write
{{- end}}
    steps:
      - uses: {{pin "actions/checkout"}}
        with:
          persist-credentials: false
      - uses: {{.SetupHac}}
      - uses: {{pin "docker/setup-qemu-action"}}
      - uses: {{pin "docker/setup-buildx-action"}}
      - uses: {{pin "docker/login-action"}}
        with:
          registry: {{.Registry}}
          username: ${{"{{"}} github.actor {{"}}"}}
          password: ${{"{{"}} secrets.GITHUB_TOKEN {{"}}"}}
      - id: build
        run: hac ci build-base --push
{{- if .Attest}}
      - uses: {{pin "actions/attest-build-provenance"}}
        with:
          subject-name: ${{"{{"}} steps.build.outputs.name {{"}}"}}
          subject-digest: ${{"{{"}} steps.build.outputs.digest {{"}}"}}
          push-to-registry: true
{{- end}}

  # Optional bot: with a GitHub App (variable HAC_APP_ID, secret HAC_APP_PRIVATE_KEY) the new
  # digest is committed to the PR branch; without it, run hac lock yourself and commit harness.lock.
  # It runs apart from base-image, so the app key never shares a job with the PR's Dockerfile build.
  lock-bot:
    needs: base-image
    if: vars.HAC_APP_ID != '' && github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository
    runs-on: ubuntu-latest
    permissions:
      contents: read
      packages: read
    steps:
      - uses: {{pin "actions/checkout"}}
        with:
          persist-credentials: false
          ref: ${{"{{"}} github.head_ref {{"}}"}}
      - uses: {{.SetupHac}}
      - uses: {{pin "docker/login-action"}}
        with:
          registry: {{.Registry}}
          username: ${{"{{"}} github.actor {{"}}"}}
          password: ${{"{{"}} secrets.GITHUB_TOKEN {{"}}"}}
      - id: app-token
        uses: {{pin "actions/create-github-app-token"}}
        with:
          app-id: ${{"{{"}} vars.HAC_APP_ID {{"}}"}}
          private-key: ${{"{{"}} secrets.HAC_APP_PRIVATE_KEY {{"}}"}}
          permission-contents: write
      - env:
          TOKEN: ${{"{{"}} steps.app-token.outputs.token {{"}}"}}
          BOT: ${{"{{"}} steps.app-token.outputs.app-slug {{"}}"}}[bot]
          HEAD_REF: ${{"{{"}} github.head_ref {{"}}"}}
          SERVER: ${{"{{"}} github.server_url {{"}}"}}
          REPO: ${{"{{"}} github.repository {{"}}"}}
        run: |
          set -euo pipefail
          hac lock --only runtime
          if git diff --quiet -- harness.lock; then exit 0; fi
          git -c user.name="$BOT" -c user.email="$BOT@users.noreply.github.com" commit -m "hac: lock base image" -- harness.lock
          git push "https://x-access-token:${TOKEN}@${SERVER#https://}/${REPO}.git" "HEAD:${HEAD_REF}"
{{- end}}
`))

type workflowData struct {
	Version, SetupHac, Branch, Registry string
	Base, Attest                        bool
}

func writeCIWorkflow(dir string, d Deps, attest, force bool, stdout, stderr io.Writer) error {
	dst := filepath.Join(dir, filepath.FromSlash(workflowPath))
	if _, err := os.Stat(dst); err == nil && !force {
		return fmt.Errorf("%s already exists; use --force to overwrite", workflowPath)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	r, _, err := policy.Resolve(teamFS{root.FS()})
	if err != nil {
		return err
	}
	rt := r.Team.Runtime
	ver := d.HacVersion
	ref := ver
	if !strings.HasPrefix(ver, "v") {
		ref = "main"
		fmt.Fprintln(stderr, "warning: dev build of hac: the workflow installs setup-hac from main")
	}
	data := workflowData{Version: ver, SetupHac: "ArtemyKessler/harness-as-a-code/setup-hac@" + ref,
		Branch: defaultBranch(dir), Base: rt.Base != "", Attest: attest || rt.Attest, Registry: "ghcr.io"}
	if rt.Image != "" {
		data.Registry = strings.SplitN(rt.Image, "/", 2)[0]
	}
	var buf bytes.Buffer
	if err := workflowTmpl.Execute(&buf, data); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(dst, buf.Bytes(), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote %s\n", workflowPath)
	if rt.Base != "" && rt.Image == "" {
		if s := imageSuggestion(dir); s != "" {
			fmt.Fprintf(stdout, "add to harness.yaml under runtime:\n  %s\n", s)
		}
	}
	fmt.Fprint(stdout, codeownersHint)
	return nil
}

func defaultBranch(dir string) string {
	out, err := exec.Command("git", "-C", dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD").Output()
	if err == nil {
		if b := strings.TrimPrefix(strings.TrimSpace(string(out)), "origin/"); b != "" {
			return b
		}
	}
	return "main"
}

var githubRemote = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)([^/]+)/([^/]+?)(?:\.git)?/?$`)

// imageSuggestion proposes runtime.image from the origin remote (GHCR names are lower case).
func imageSuggestion(dir string) string {
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	m := githubRemote.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		return ""
	}
	return "runtime.image: ghcr.io/" + strings.ToLower(m[1]) + "/" + strings.ToLower(m[2]) + "/hac-base"
}
