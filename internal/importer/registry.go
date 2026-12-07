package importer

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Registry answers the latest version of a package.
type Registry interface {
	Latest(eco, name string) (string, error)
}

type httpRegistry struct {
	c         *http.Client
	npm, pypi string
}

// HTTPRegistry reads npm and PyPI metadata. Empty bases mean the public registries.
func HTTPRegistry(c *http.Client, npmBase, pypiBase string) Registry {
	if npmBase == "" {
		npmBase = "https://registry.npmjs.org"
	}
	if pypiBase == "" {
		pypiBase = "https://pypi.org/pypi"
	}
	return httpRegistry{c: c, npm: strings.TrimRight(npmBase, "/"), pypi: strings.TrimRight(pypiBase, "/")}
}

func (r httpRegistry) Latest(eco, name string) (string, error) {
	var u string
	switch eco {
	case "npm":
		u = r.npm + "/" + strings.Replace(url.PathEscape(name), "%40", "@", 1)
		u = strings.Replace(u, "%2F", "%2f", 1)
	case "pypi":
		u = r.pypi + "/" + url.PathEscape(name) + "/json"
	default:
		return "", fmt.Errorf("unknown ecosystem %q", eco)
	}
	resp, err := r.c.Get(u)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", u, resp.Status)
	}
	var doc struct {
		DistTags struct {
			Latest string `json:"latest"`
		} `json:"dist-tags"`
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 64<<20)).Decode(&doc); err != nil {
		return "", err
	}
	v := doc.DistTags.Latest
	if eco == "pypi" {
		v = doc.Info.Version
	}
	if v == "" {
		return "", fmt.Errorf("%s: no latest version", u)
	}
	return v, nil
}

// Offline makes no requests (--offline).
type Offline struct{}

func (Offline) Latest(string, string) (string, error) { return "", errors.New("offline") }

var leadingInt = regexp.MustCompile(`^v?(\d+)`)

func major(v string) (int, bool) {
	m := leadingInt.FindStringSubmatch(v)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// PinVersions gives versions to packages: a team package without a version gets the latest major as a range
// (hac lock pins it), a personal package gets one exact version (§5, §4.1).
func PinVersions(servers []Placed, reg Registry) ([]Placed, []Note) {
	var out []Placed
	var notes []Note
	for _, p := range servers {
		if p.MCP.Package == "" {
			out = append(out, p)
			continue
		}
		pkg, err := spec.ParsePackage(p.MCP.Package)
		if err != nil {
			out = append(out, p)
			continue
		}
		if p.Layer == Team && !p.WantVersion {
			out = append(out, p)
			continue
		}
		if p.Layer == Personal && pkg.Exact() {
			out = append(out, p)
			continue
		}
		latest, err := reg.Latest(pkg.Eco, pkg.Name)
		mj, okMajor := major(latest)
		if err != nil || !okMajor {
			why := "реестр недоступен"
			if err != nil {
				why += ": " + err.Error()
			}
			if p.Layer == Team {
				if pkg.Eco == "npm" {
					pkg.Spec = "*"
				}
				p.MCP.Package, p.WantVersion = pkg.String(), false
				notes = append(notes, Note{Origin: p.Origin, Text: fmt.Sprintf("%s: версия %s не уточнена (%s); hac lock закрепит последнюю", p.Name, pkg.Name, why), Carried: true})
				out = append(out, p)
			} else {
				notes = append(notes, Note{Origin: p.Origin, Text: fmt.Sprintf("личный %s пропущен: нужна точная версия %s, а %s; укажите её и добавьте сервер в harness.local.yaml", p.Name, pkg.Name, why)})
			}
			continue
		}
		switch {
		case p.Layer == Team && pkg.Eco == "npm":
			pkg.Spec = fmt.Sprintf("^%d", mj)
		case p.Layer == Team:
			pkg.Spec = fmt.Sprintf(">=%d,<%d", mj, mj+1)
		default:
			if pkg.Eco == "npm" && pkg.Spec != "" && pkg.Spec != "*" {
				c, cerr := semver.NewConstraint(pkg.Spec)
				v, verr := semver.NewVersion(latest)
				if cerr != nil || verr != nil || !c.Check(v) {
					notes = append(notes, Note{Origin: p.Origin, Text: fmt.Sprintf("личный %s пропущен: последняя версия %s (%s) вне диапазона %s; укажите точную версию", p.Name, pkg.Name, latest, pkg.Spec)})
					continue
				}
			}
			if pkg.Eco == "npm" {
				pkg.Spec = latest
			} else {
				pkg.Spec = "==" + latest
			}
		}
		p.MCP.Package, p.WantVersion = pkg.String(), false
		out = append(out, p)
	}
	return out, notes
}

// agentPackages are the npm packages of the agent CLIs.
var agentPackages = map[string]struct{ bin, pkg string }{
	"claude-code": {"claude", "@anthropic-ai/claude-code"},
	"codex":       {"codex", "@openai/codex"},
}

var versionIn = regexp.MustCompile(`(\d+)\.\d+\.\d+`)

// HostAgentVersions takes the major version of each agent CLI on the host, else the registry's latest.
func HostAgentVersions(run func(name string, args ...string) ([]byte, error), reg Registry) (AgentVersions, []Note) {
	v := AgentVersions{}
	var notes []Note
	for _, a := range spec.SupportedAgents {
		ap := agentPackages[a]
		if out, err := run(ap.bin, "--version"); err == nil {
			if m := versionIn.FindStringSubmatch(string(out)); m != nil {
				v[a] = m[1] + ".x"
				continue
			}
		}
		if latest, err := reg.Latest("npm", ap.pkg); err == nil {
			if mj, ok := major(latest); ok {
				v[a] = fmt.Sprintf("%d.x", mj)
				notes = append(notes, Note{Text: fmt.Sprintf("%s нет на хосте: версия %d.x взята из реестра", ap.bin, mj), Carried: true})
				continue
			}
		}
		v[a] = ""
		notes = append(notes, Note{Text: fmt.Sprintf("%s нет на хосте, реестр не ответил", ap.bin), Carried: true})
	}
	return v, notes
}
