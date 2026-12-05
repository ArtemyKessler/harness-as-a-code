# hac-runtime: the linux hac binary and the Codex protect-paths hook, copied into sandbox images.
# Build with `make runtime-image` (context: build/out).
FROM scratch
COPY hac /hac/hac
COPY protect-paths /hac/protect-paths
