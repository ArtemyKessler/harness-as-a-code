# Install

## Requirements

- **Linux or macOS**, amd64 or arm64. On Windows, use WSL 2 and the Linux binary.
- **Docker 26 or newer** with Compose v2 (Docker Desktop, OrbStack, Colima or Docker Engine). Older versions resolve DNS of internal networks through the host, which breaks the network isolation.
- **git**.
- **npm** and/or **uv** on the host, only if your harness uses `package:` MCP servers (`hac lock` resolves their dependency trees with them).
- Run `hac` as a regular user, not root: the agent's user in the container gets your UID.

## Install script

```sh
curl -fsSL https://github.com/ArtemyKessler/harness-as-a-code/releases/latest/download/install.sh | sh
```

The script picks the binary for your OS and architecture, checks it against the release's `SHA256SUMS`, and installs it to `/usr/local/bin` if that is writable, otherwise to `~/.local/bin`. It also tells you if Docker is missing or too old.

Options:

```sh
curl -fsSL https://github.com/ArtemyKessler/harness-as-a-code/releases/latest/download/install.sh \
  | sh -s -- --version v0.1.0 --dir ~/bin
```

| Option | Environment | Default |
|---|---|---|
| `--version <tag>` | `HAC_VERSION` | the latest release |
| `--dir <path>` | `HAC_INSTALL_DIR` | `/usr/local/bin` if writable, else `~/.local/bin` |

Check the result:

```sh
hac version
```

```text
hac v0.1.0
runtime image: ghcr.io/artemykessler/hac-runtime:v0.1.0@sha256:…
```

The **runtime image** holds the Linux `hac` binary and the hook scripts that `hac up` copies into the sandbox containers. A release binary refers to it by digest, so Docker pulls exactly the image built together with that binary.

## Manual download

Every [release](https://github.com/ArtemyKessler/harness-as-a-code/releases) has `hac-linux-amd64`, `hac-linux-arm64`, `hac-darwin-amd64`, `hac-darwin-arm64`, `install.sh` and `SHA256SUMS`.

```sh
os=darwin arch=arm64 v=v0.1.0
curl -fsSLO https://github.com/ArtemyKessler/harness-as-a-code/releases/download/$v/hac-$os-$arch
curl -fsSLO https://github.com/ArtemyKessler/harness-as-a-code/releases/download/$v/SHA256SUMS
sha256sum --ignore-missing -c SHA256SUMS     # macOS: shasum -a 256 --ignore-missing -c SHA256SUMS
install -m 0755 hac-$os-$arch ~/.local/bin/hac
```

## Verify provenance

Release binaries and the runtime image carry GitHub build provenance attestations: you can check that they were built by this repository's release workflow from the tagged commit.

```sh
gh attestation verify hac-darwin-arm64 --repo ArtemyKessler/harness-as-a-code
gh attestation verify oci://ghcr.io/artemykessler/hac-runtime:v0.1.0 --repo ArtemyKessler/harness-as-a-code
```

## Pin the version for the team

`hac lock` records the `hac` version in `harness.lock`, and a `hac` of another minor version refuses that lock. Pin the same minor version for everyone, e.g. in your onboarding script:

```sh
curl -fsSL https://github.com/ArtemyKessler/harness-as-a-code/releases/latest/download/install.sh | sh -s -- --version v0.1.3
```

## Upgrade and uninstall

Run the install script again to upgrade (it replaces the binary). To uninstall, stop the sandboxes of your projects and remove the binary and its state:

```sh
hac down --volumes        # in each project; keeps refusing while the agent has unfetched work
rm "$(command -v hac)"
rm -rf "${XDG_CACHE_HOME:-$HOME/.cache}/hac" ~/.config/hac
rm -rf ~/Library/Caches/hac   # macOS: the git cache of hac lock
```

If you let `hac up` add `Include ~/.config/hac/ssh/config.d/*` to `~/.ssh/config`, remove that line too.

Agent login volumes (`hac-auth-<agent>-<profile>`) survive `hac down --volumes`; remove them with `hac logout <agent>`.

## Build from source

```sh
git clone https://github.com/ArtemyKessler/harness-as-a-code
cd harness-as-a-code
make build            # bin/hac
make runtime-image    # hac-runtime:dev, needed by a source build
```

A source build uses the local image `hac-runtime:dev`; build it with `make runtime-image` before `hac up`. Go 1.24 is required. See [Contributing](contributing.md).
