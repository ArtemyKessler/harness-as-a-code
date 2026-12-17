package plan

import (
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
)

func TestPinsRuntime(t *testing.T) {
	l := &lock.Lock{Images: map[string]lock.ImagePin{"runtime": {Ref: "harness/runtime/Dockerfile", Image: "ghcr.io/a/b", Context: "sha256:cc", Digest: "sha256:dd"}}}
	if got := Pins(l)["image:runtime"]; got != "ghcr.io/a/b@sha256:dd context=sha256:cc" {
		t.Fatal(got)
	}
	l.Images["runtime"] = lock.ImagePin{Image: "ghcr.io/a/b", Context: "sha256:cc"}
	if got := Pins(l)["image:runtime"]; got != "ghcr.io/a/b (not built) context=sha256:cc" {
		t.Fatal(got)
	}
}
