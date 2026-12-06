# hac-runtime: the linux hac binary and the agent hook scripts (protect-paths, audit-hook, sync-hook), copied into sandbox images.
# Build with `make runtime-image` (context: build/out).
FROM scratch
COPY hac /hac/hac
COPY protect-paths /hac/protect-paths
COPY audit-hook /hac/audit-hook
COPY sync-hook /hac/sync-hook
