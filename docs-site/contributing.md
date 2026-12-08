# Contributing

## Build and test

```sh
make build           # bin/hac
make test            # unit tests
make runtime-image   # hac-runtime:dev, the runtime image a source build uses (needs Docker)
make e2e             # live sandbox tests (needs Docker 26+)
make dist VERSION=v0.0.0-test   # release binaries and SHA256SUMS in dist/
```

Go 1.24 (`GOTOOLCHAIN=local`). Design documents are in `docs/superpowers/specs/`, implementation plans in `docs/superpowers/plans/`.

`make e2e` brings up a sandbox from `e2e/testdata/repo` and checks the network, the MCP bridge, secrets, npm MCP packages, the remote MCP relay, `hac egress suggest`, `hac import`, clone isolation, sync and `hac fetch`, harness protection, drift, SSH, volumes, change requests, the journal, commit trailers and agent sign-in. Environment variables:

- `HAC_E2E_INTERNET=1`: also test registry access through TLS interception (needs direct internet from containers);
- `HAC_E2E_PROXY_CA=<file>`: for environments where the internet is reachable only through an intercepting HTTPS proxy on loopback without Debian mirrors;
- `HAC_E2E_KEEP=1`: keep the sandbox after the tests.

## Documentation

This site is built with [Zensical](https://zensical.org) from `docs-site/` and `mkdocs.yml`, and published to GitHub Pages on every push to `main`.

```sh
python3 -m venv .venv && .venv/bin/pip install -r requirements-docs.txt
.venv/bin/zensical serve      # http://localhost:8000
```

## Releases

A release is cut by pushing a tag `vX.Y.Z` (or `vX.Y.Z-rc.N` for a pre-release). The `release` workflow:

1. runs the unit tests;
2. builds the runtime image for `linux/amd64` and `linux/arm64`, pushes it to `ghcr.io/artemykessler/hac-runtime:<tag>` and attests its provenance;
3. builds `hac` for Linux and macOS (amd64, arm64) with the version and the digest-pinned runtime image compiled in, and attests their provenance;
4. creates the GitHub release with the binaries, `install.sh` and `SHA256SUMS`.

```sh
git tag -a v0.1.0 -m "v0.1.0" && git push origin v0.1.0
```

The runtime image package on GHCR must be public, otherwise `hac up` cannot pull it without `docker login`.

## License

hac is licensed under the [Apache License 2.0](https://github.com/ArtemyKessler/harness-as-a-code/blob/main/LICENSE). Copyright 2026 Artemii Kessler; see [NOTICE](https://github.com/ArtemyKessler/harness-as-a-code/blob/main/NOTICE).

Unless you state otherwise, a contribution you submit is licensed under the same terms (section 5 of the license).
