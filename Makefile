VERSION ?= dev
# RUNTIME_IMAGE: the runtime image the built hac copies into sandboxes; releases pass a digest-pinned GHCR ref.
RUNTIME_IMAGE ?= hac-runtime:dev
PKG := github.com/ArtemyKessler/harness-as-a-code/internal/version
LDFLAGS := -s -w -X $(PKG).Version=$(VERSION) -X $(PKG).RuntimeImage=$(RUNTIME_IMAGE)
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
export GOTOOLCHAIN := local

.PHONY: build test runtime-image runtime-context dist e2e

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/hac ./cmd/hac

test:
	go test ./...

# build/out: the runtime image build context, a linux hac per architecture (hac-amd64, hac-arm64) and the hook scripts.
runtime-context:
	mkdir -p build/out
	for arch in amd64 arm64; do \
		GOOS=linux GOARCH=$$arch CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o build/out/hac-$$arch ./cmd/hac || exit 1; \
	done
	cp build/protect-paths build/audit-hook build/sync-hook build/out/

# hac-runtime:dev for the Docker daemon's architecture (no golang image needed).
runtime-image: runtime-context
	docker build -q -f build/runtime.Dockerfile -t hac-runtime:dev build/out

# dist: release binaries hac-<os>-<arch> and SHA256SUMS.
dist:
	mkdir -p dist
	for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/hac-$$os-$$arch ./cmd/hac || exit 1; \
	done
	cp install.sh dist/install.sh
	cd dist && sha256sum hac-* install.sh > SHA256SUMS

e2e: runtime-image build
	go test -tags e2e ./e2e/ -v -timeout 30m
