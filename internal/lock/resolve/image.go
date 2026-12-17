package resolve

import (
	"errors"
	"fmt"
	"maps"
	"net/http"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"

	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
)

// ImageInfo reads the digest, platforms and labels of repo:tag with the local registry
// credentials. Labels must be identical across the platform images.
func ImageInfo() func(ref string) (lock.ImageInfo, error) {
	return func(ref string) (lock.ImageInfo, error) {
		r, err := name.ParseReference(ref)
		if err != nil {
			return lock.ImageInfo{}, err
		}
		opts := []remote.Option{remote.WithAuthFromKeychain(authn.DefaultKeychain)}
		desc, err := remote.Get(r, opts...)
		if err != nil {
			var te *transport.Error
			if errors.As(err, &te) && te.StatusCode == http.StatusNotFound {
				return lock.ImageInfo{}, fmt.Errorf("%s: %w", ref, lock.ErrImageNotFound)
			}
			if errors.As(err, &te) && (te.StatusCode == http.StatusUnauthorized || te.StatusCode == http.StatusForbidden) {
				return lock.ImageInfo{}, fmt.Errorf("%s: %w: %v", ref, lock.ErrImageNoAccess, err)
			}
			return lock.ImageInfo{}, err
		}
		info := lock.ImageInfo{Digest: desc.Digest.String()}
		var imgs []v1.Image
		if desc.MediaType.IsIndex() {
			idx, err := desc.ImageIndex()
			if err != nil {
				return info, err
			}
			im, err := idx.IndexManifest()
			if err != nil {
				return info, err
			}
			for _, m := range im.Manifests {
				if m.Platform == nil || m.Platform.OS == "unknown" { // buildx attestation manifests
					continue
				}
				img, err := idx.Image(m.Digest)
				if err != nil {
					return info, err
				}
				info.Platforms = append(info.Platforms, m.Platform.OS+"/"+m.Platform.Architecture)
				imgs = append(imgs, img)
			}
		} else {
			img, err := desc.Image()
			if err != nil {
				return info, err
			}
			cf, err := img.ConfigFile()
			if err != nil {
				return info, err
			}
			info.Platforms = []string{cf.OS + "/" + cf.Architecture}
			imgs = []v1.Image{img}
		}
		for i, img := range imgs {
			cf, err := img.ConfigFile()
			if err != nil {
				return info, err
			}
			if i == 0 {
				info.Labels = cf.Config.Labels
			} else if !maps.Equal(info.Labels, cf.Config.Labels) {
				return info, fmt.Errorf("%s: platform images carry different labels", ref)
			}
		}
		return info, nil
	}
}
