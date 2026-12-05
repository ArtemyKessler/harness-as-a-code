package lock

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

type Options struct {
	Upgrade    bool
	HacVersion string
}

// Generate pins everything external or executable in the team layer. prev may be nil; without
// Upgrade its pins are kept while they still match the declaration, so no network is needed.
func Generate(r *spec.Resolved, fsys fs.FS, prev *Lock, res Resolvers, opt Options) (*Lock, error) {
	if prev == nil {
		prev = &Lock{}
	}
	t := r.Team
	l := &Lock{
		LockVersion: 1,
		Hac:         opt.HacVersion,
		Agents:      map[string]AgentPin{},
		Images:      map[string]ImagePin{},
		Skills:      map[string]SkillPin{},
		Files:       map[string]string{},
	}

	for _, a := range keys(t.Agents) {
		pkg := AgentPackages[a]
		rng := t.Agents[a].Version
		old := prev.Agents[a]
		current := ""
		if old.Package == pkg {
			current = old.Version
		}
		var versions []string
		if opt.Upgrade || current == "" || !satisfies(rng, current) {
			var err error
			if versions, err = res.Versions(pkg); err != nil {
				return nil, fmt.Errorf("%s: %w", pkg, err)
			}
		}
		v, err := PickVersion(rng, versions, current, opt.Upgrade)
		if err != nil {
			return nil, fmt.Errorf("agents.%s (%s): %w", a, pkg, err)
		}
		l.Agents[a] = AgentPin{Range: rng, Package: pkg, Version: v}
	}

	for _, name := range keys(t.MCP) {
		m := t.MCP[name]
		if m.Command != "" {
			p := path.Clean(m.Command)
			h, err := HashFile(fsys, p)
			if err != nil {
				return nil, err
			}
			l.Files[p] = h
			continue
		}
		key := "mcp:" + name
		pin := ImagePin{Ref: m.Image}
		switch {
		case strings.Contains(m.Image, "@sha256:"):
			pin.Digest = m.Image[strings.LastIndex(m.Image, "@")+1:]
			if !digestRe.MatchString(pin.Digest) {
				return nil, fmt.Errorf("mcp.%s image %s: malformed sha256 digest", name, m.Image)
			}
		case !opt.Upgrade && prev.Images[key].Ref == m.Image && prev.Images[key].Digest != "":
			pin.Digest = prev.Images[key].Digest
		default:
			d, err := res.Digest(m.Image)
			if err != nil {
				return nil, fmt.Errorf("mcp.%s image %s: %w", name, m.Image, err)
			}
			pin.Digest = d
		}
		l.Images[key] = pin
	}

	if t.Runtime.Base != "" {
		p := path.Clean(t.Runtime.Base)
		h, err := HashFile(fsys, p)
		if err != nil {
			return nil, fmt.Errorf("runtime.base: %w", err)
		}
		pin := ImagePin{Ref: p, Dockerfile: h}
		if old := prev.Images["runtime"]; old.Dockerfile == h {
			pin.Digest = old.Digest
		}
		l.Images["runtime"] = pin
	}

	for _, h := range t.Hooks.PreTool {
		p := path.Clean(h.Run)
		sum, err := HashFile(fsys, p)
		if err != nil {
			return nil, err
		}
		l.Files[p] = sum
	}

	for _, s := range r.Expanded.Skills {
		if r.Origin["skill:"+s] != spec.LayerTeam {
			continue
		}
		if !spec.IsRemote(s) {
			h, err := HashTree(fsys, s)
			if err != nil {
				return nil, err
			}
			l.Files[s] = h
			continue
		}
		if old, ok := prev.Skills[s]; ok && !opt.Upgrade {
			l.Skills[s] = old
			continue
		}
		url, ref, err := SplitGitRef(s)
		if err != nil {
			return nil, err
		}
		commit, tree, err := res.Git(url, ref)
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", s, err)
		}
		h, err := HashTree(tree, ".")
		if err != nil {
			return nil, err
		}
		l.Skills[s] = SkillPin{Commit: commit, SHA256: h}
	}
	return l, nil
}

func satisfies(rng, v string) bool {
	_, err := PickVersion(rng, nil, v, false)
	return err == nil
}
