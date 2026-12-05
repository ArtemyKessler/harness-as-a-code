package lock

import (
	"fmt"
	"testing/fstest"
)

type fakes struct {
	versions map[string][]string
	digests  map[string]string
	trees    map[string]fstest.MapFS // "url@ref" → tree
	commits  map[string]string
	calls    map[string]int
	fail     string // resolver name that fails: "versions", "digest", "git"
}

func newFakes() *fakes {
	return &fakes{
		versions: map[string][]string{
			"@anthropic-ai/claude-code": {"2.0.1", "2.3.0", "2.4.0-beta.1", "3.0.0"},
			"@openai/codex":             {"0.8.0", "0.9.1", "1.0.0"},
		},
		digests: map[string]string{"ghcr.io/x:1.2": "sha256:" + hex64},
		trees: map[string]fstest.MapFS{
			"https://github.com/acme/team-skills@v1.4": {"SKILL.md": {Data: []byte("skill")}},
		},
		commits: map[string]string{"https://github.com/acme/team-skills@v1.4": hex64[:40]},
		calls:   map[string]int{},
	}
}

func (f *fakes) resolvers() Resolvers {
	return Resolvers{
		Versions: func(pkg string) ([]string, error) {
			f.calls["versions"]++
			if f.fail == "versions" {
				return nil, fmt.Errorf("registry down")
			}
			return f.versions[pkg], nil
		},
		Digest: func(ref string) (string, error) {
			f.calls["digest"]++
			if f.fail == "digest" {
				return "", fmt.Errorf("registry down")
			}
			d, ok := f.digests[ref]
			if !ok {
				return "", fmt.Errorf("no such image")
			}
			return d, nil
		},
		Git: func(url, ref string) (string, string, error) {
			f.calls["git"]++
			if f.fail == "git" {
				return "", "", fmt.Errorf("git down")
			}
			k := url + "@" + ref
			t, ok := f.trees[k]
			if !ok {
				return "", "", fmt.Errorf("no such repo")
			}
			h, err := HashTree(t, ".")
			return f.commits[k], h, err
		},
	}
}
