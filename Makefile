VERSION ?= dev
PKG := github.com/ArtemyKessler/harness-as-a-code/internal/version
export GOTOOLCHAIN := local

.PHONY: build test runtime-image e2e

build:
	go build -ldflags "-X $(PKG).Version=$(VERSION)" -o bin/hac ./cmd/hac

test:
	go test ./...

# hac-runtime:dev holds a linux hac for the Docker daemon's architecture (no golang image needed).
runtime-image:
	mkdir -p build/out
	GOOS=linux GOARCH=$$(docker version -f '{{.Server.Arch}}') CGO_ENABLED=0 \
		go build -ldflags "-X $(PKG).Version=$(VERSION)" -o build/out/hac ./cmd/hac
	cp build/protect-paths build/audit-hook build/sync-hook build/out/
	docker build -q -f build/runtime.Dockerfile -t hac-runtime:dev build/out

e2e: runtime-image build
	go test -tags e2e ./e2e/ -v -timeout 30m
