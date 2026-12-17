package resolve

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
)

func labeled(t *testing.T, labels map[string]string) v1.Image {
	t.Helper()
	img, err := random.Image(64, 1)
	if err != nil {
		t.Fatal(err)
	}
	cf, _ := img.ConfigFile()
	cf.Config.Labels = labels
	img, err = mutate.ConfigFile(img, cf)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestImageInfo(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := mustHost(t, srv.URL)
	labels := map[string]string{"dev.hac.context": "sha256:aa"}
	idx := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{Add: labeled(t, labels), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}}},
		mutate.IndexAddendum{Add: labeled(t, labels), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "arm64"}}},
	)
	ref, _ := name.ParseReference(host + "/acme/base:ctx-aa")
	if err := remote.WriteIndex(ref, idx); err != nil {
		t.Fatal(err)
	}
	want, _ := idx.Digest()
	info, err := ImageInfo()(host + "/acme/base:ctx-aa")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(info.Platforms)
	if info.Digest != want.String() || !slices.Equal(info.Platforms, []string{"linux/amd64", "linux/arm64"}) || info.Labels["dev.hac.context"] != "sha256:aa" {
		t.Fatalf("%+v", info)
	}
	// single-platform image and differing labels
	single, _ := name.ParseReference(host + "/acme/base:single")
	remote.Write(single, labeled(t, labels))
	if info, err := ImageInfo()(host + "/acme/base:single"); err != nil || len(info.Platforms) != 1 {
		t.Fatalf("%+v %v", info, err)
	}
	mixed := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{Add: labeled(t, labels), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}}},
		mutate.IndexAddendum{Add: labeled(t, map[string]string{"dev.hac.context": "sha256:bb"}), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "arm64"}}},
	)
	mref, _ := name.ParseReference(host + "/acme/base:mixed")
	remote.WriteIndex(mref, mixed)
	if _, err := ImageInfo()(host + "/acme/base:mixed"); err == nil {
		t.Fatal("differing labels accepted")
	}
	if _, err := ImageInfo()(host + "/acme/base:nope"); !errors.Is(err, lock.ErrImageNotFound) {
		t.Fatalf("missing tag: %v", err)
	}
}

func mustHost(t *testing.T, raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}

func TestImageInfoDenied(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"errors":[{"code":"DENIED","message":"requested access to the resource is denied"}]}`))
	}))
	defer srv.Close()
	_, err := ImageInfo()(mustHost(t, srv.URL) + "/acme/base:ctx-aa")
	if !errors.Is(err, lock.ErrImageNoAccess) {
		t.Fatalf("err %v", err)
	}
}
