# CI for harness repositories

`hac init --ci` adds a GitHub Actions workflow, `.github/workflows/hac.yml`, to a repository that already has a `harness.yaml`. On every pull request it:

- **checks the harness** (`hac ci check`): the declaration and policies, that `harness.lock` matches them, that the personal layer is not committed, that the guard hooks `hac init` wrote are untouched, and that the locked base image exists in the registry for `linux/amd64` and `linux/arm64` with the right labels;
- **comments the environment diff** (`hac ci plan` + `hac ci comment`): what the branch changes in the agent's environment compared with the merge base. Network, secrets, permissions, MCP servers, hooks and the base image come first under *Needs attention*. The comment is updated in place on every push;
- **builds the base image** (`hac ci build-base`) when `runtime.base` is declared: for both platforms, pushed to `runtime.image` under a tag derived from the build context, so an unchanged context is never rebuilt.

```sh
hac init --ci            # write the workflow
hac init --ci --attest   # also attest the base image (see below)
hac init --ci --force    # regenerate after upgrading hac
```

The workflow installs hac with the [`setup-hac`](https://github.com/ArtemyKessler/harness-as-a-code/tree/main/setup-hac) action, which reads the exact version from `harness.lock` and checks the download against the release's `SHA256SUMS`.

## Your own base image

```yaml
runtime:
  base: harness/runtime/Dockerfile   # its directory is the build context
  image: ghcr.io/acme/app/hac-base   # where CI publishes the image (repository, no tag)
```

The build context is the Dockerfile's directory (it cannot be the repository root), filtered by its `.dockerignore`. hac hashes it from the git index (file names with control characters are refused), so a Windows checkout with CRLF line endings hashes the same as Linux CI, and builds exactly the files it hashed. The image tag is `ctx-<hash>`.

Changing the base image:

1. Edit the Dockerfile or the files next to it and try it locally: `hac up --build`.
2. Push the branch and open a pull request. The job `base-image` builds and pushes the new image. `check` fails until `harness.lock` has its digest.
3. Run `hac lock` (it refuses while files that go into the image have uncommitted changes; files excluded by `.dockerignore` do not count), commit `harness.lock` and push. `check` turns green. Everyone who runs `hac up` after the merge pulls the image by digest instead of building it.

If `check` reports that the `ctx-` tag points to a different digest than `harness.lock`, the tag was pushed again (a rebuild, or two builds of the same context at once). Builds are not bit-for-bit reproducible, so the new image has a new digest. If the push came from your own CI, run `hac lock --only runtime --upgrade`, commit `harness.lock` and push; otherwise find out who pushed the tag first.

A private package on GHCR needs `docker login ghcr.io` with a token that has `read:packages` on every developer machine, or the package's visibility set to *internal* or *public*.

### Optional bot

To skip step 3, create a GitHub App with *Contents: read and write* on the repository, then add the repository variable `HAC_APP_ID` and the secret `HAC_APP_PRIVATE_KEY`. A separate job, `lock-bot`, then runs after `base-image`: it runs `hac lock --only runtime` and commits `harness.lock` to the pull request branch. The app key never enters the job that builds the pull request's Dockerfile, and the app token it gets can only write repository contents. Commits made with the workflow's own `GITHUB_TOKEN` would not re-run the checks, which is why an app is needed. The bot never runs for pull requests from forks.

### Attestations

With `runtime.attest: true` (and `hac init --ci --attest`) the job also creates a GitHub artifact attestation, and `hac ci check` and `hac up` verify it with the `gh` CLI. The attestation must be signed by this repository's `.github/workflows/hac.yml` (the repository comes from `GITHUB_REPOSITORY` in CI and from the `origin` remote locally). In CI the check step gets `GH_TOKEN` from the generated workflow. On a developer machine without `gh`, without a `gh auth login`, or with an `origin` that is not on github.com, `hac up` prints a warning and goes on; `hac ci check` fails. GitHub offers attestations for public repositories and, for private ones, on GitHub Enterprise Cloud only. Without them the image is still tied to its context by its labels and by the digest in `harness.lock`, which changes only through a reviewed pull request.

## What the workflow never does

- It runs on `pull_request` and `push`, never on `pull_request_target`: a harness or Dockerfile from a pull request never gets a token that can write to the repository, or the repository's secrets. Pull requests from forks get the report in the job summary instead of a comment.
- Every job declares its own minimal permissions; third-party actions are pinned by commit SHA; checkouts do not keep credentials.
- Anyone who can push a branch to the repository can publish an image to `runtime.image`. Keep `harness.yaml`, `harness.lock`, `harness/` and `.github/workflows/hac.yml` under `CODEOWNERS` and protect the default branch with required reviews and the `hac` checks: that part is up to the team.
