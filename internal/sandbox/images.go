// Package sandbox renders the compose-backend sandbox (spec §5.5, §7) from a resolved harness.
// It is pure: no network, Docker or os/exec; files come in through fs.FS.
package sandbox

// EnvoyImage is the egress proxy of every sandbox component.
const EnvoyImage = "docker.io/envoyproxy/envoy:v1.36.13@sha256:93e25ef06d87a908a1114e8dff9a2b3a3046fbbfda7e644d448d752332633de6"

// DefaultBase is the agent image base when runtime.base is not declared.
const DefaultBase = "docker.io/library/node:22-bookworm-slim@sha256:be979e5523c76fa4d5ca4ebd3099078f220aa47ec39c48ad5b5df9314debd6eb"

// UVImage is the base of PyPI package MCPs: python with uv (import design §4.1).
const UVImage = "ghcr.io/astral-sh/uv:python3.12-bookworm-slim@sha256:e5b65587bce7de595f299855d7385fe7fca39b8a74baa261ba1b7147afa78e58"
