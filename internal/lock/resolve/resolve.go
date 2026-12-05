// Package resolve implements lock.Resolvers against npm, OCI registries and git.
package resolve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
)

// NPM lists published versions of a package from an npm registry.
func NPM(baseURL string, client *http.Client) func(pkg string) ([]string, error) {
	return func(pkg string) ([]string, error) {
		// Scoped packages are fetched as /@scope%2fname.
		u := strings.TrimSuffix(baseURL, "/") + "/" + strings.Replace(pkg, "/", "%2f", 1)
		resp, err := client.Get(u)
		if err != nil {
			return nil, fmt.Errorf("npm %s: %w", pkg, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("npm %s: %s", pkg, resp.Status)
		}
		var doc struct {
			Versions map[string]json.RawMessage `json:"versions"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
			return nil, fmt.Errorf("npm %s: %w", pkg, err)
		}
		out := make([]string, 0, len(doc.Versions))
		for v := range doc.Versions {
			out = append(out, v)
		}
		return out, nil
	}
}

// Images resolves repo:tag to its manifest digest using the local registry credentials.
func Images() func(ref string) (string, error) {
	return func(ref string) (string, error) {
		r, err := name.ParseReference(ref)
		if err != nil {
			return "", err
		}
		desc, err := remote.Head(r, remote.WithAuthFromKeychain(authn.DefaultKeychain))
		if err != nil {
			return "", err
		}
		return desc.Digest.String(), nil
	}
}

// Git fetches url@ref into cacheDir and returns the commit and its file tree (without .git).
func Git(cacheDir string) func(url, ref string) (string, fs.FS, error) {
	return func(repoURL, ref string) (string, fs.FS, error) {
		sum := sha256.Sum256([]byte(repoURL))
		repo := filepath.Join(cacheDir, "repos", hex.EncodeToString(sum[:8]))
		if _, err := os.Stat(filepath.Join(repo, "HEAD")); err != nil {
			if err := os.MkdirAll(repo, 0o755); err != nil {
				return "", nil, err
			}
			if _, err := git(repo, "init", "-q", "--bare"); err != nil {
				return "", nil, err
			}
		}
		if _, err := git(repo, "fetch", "-q", "--depth", "1", repoURL, ref); err != nil {
			return "", nil, err
		}
		commit, err := git(repo, "rev-parse", "FETCH_HEAD^{commit}")
		if err != nil {
			return "", nil, err
		}
		tree := filepath.Join(cacheDir, "trees", commit)
		if _, err := os.Stat(tree); err != nil {
			tmp := tree + ".tmp"
			_ = os.RemoveAll(tmp)
			if err := os.MkdirAll(tmp, 0o755); err != nil {
				return "", nil, err
			}
			if _, err := gitIn(repo, tmp, "--work-tree", tmp, "checkout", "-q", commit, "--", "."); err != nil {
				return "", nil, err
			}
			if err := os.Rename(tmp, tree); err != nil {
				return "", nil, err
			}
		}
		return commit, os.DirFS(tree), nil
	}
}

func git(gitDir string, args ...string) (string, error) { return gitIn(gitDir, gitDir, args...) }

func gitIn(gitDir, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir", gitDir}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// Default returns resolvers for the public npm registry, OCI registries and git over https.
func Default() lock.Resolvers {
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = os.TempDir()
	}
	return lock.Resolvers{
		Versions: NPM("https://registry.npmjs.org", &http.Client{Timeout: 30 * time.Second}),
		Digest:   Images(),
		Git:      Git(filepath.Join(cache, "hac", "git")),
	}
}
