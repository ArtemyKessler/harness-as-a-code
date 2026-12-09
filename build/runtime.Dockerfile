# hac-runtime: the linux hac binary and the agent hook scripts (protect-paths, audit-hook, sync-hook), copied into sandbox images.
# Build with `make runtime-image` (context: build/out, holding hac-<arch> for each target arch).
# Releases build it for linux/amd64 and linux/arm64 and push it to GHCR (.github/workflows/release.yml).
FROM scratch
ARG TARGETARCH
LABEL org.opencontainers.image.source="https://github.com/ArtemyKessler/harness-as-a-code" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.description="hac runtime: the linux hac binary and agent hook scripts for hac sandboxes"
COPY hac-${TARGETARCH} /hac/hac
COPY protect-paths /hac/protect-paths
COPY audit-hook /hac/audit-hook
COPY sync-hook /hac/sync-hook
