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
	Runtime    *RuntimeInput // required when runtime.base is declared
	Only       string        // "" or "runtime": re-pin only the base image, copy the rest of prev
	Warn       func(string)  // receives non-fatal findings (e.g. base image not built yet)
}

// Generate pins everything external or executable in the team layer. prev may be nil; without
// Upgrade its pins are kept while they still match the declaration, so no network is needed.
// The returned map holds lockfiles (repo path → content) that hac lock must write.
func Generate(r *spec.Resolved, fsys fs.FS, prev *Lock, res Resolvers, opt Options) (*Lock, map[string][]byte, error) {
	if prev == nil {
		prev = &Lock{}
	}
	if opt.Warn == nil {
		opt.Warn = func(string) {}
	}
	t := r.Team
	if opt.Only == "runtime" {
		return onlyRuntime(t, prev, res, opt)
	} else if opt.Only != "" {
		return nil, nil, fmt.Errorf("--only %s: only \"runtime\" is supported", opt.Only)
	}
	l := &Lock{
		LockVersion: 1,
		Hac:         opt.HacVersion,
		Agents:      map[string]AgentPin{},
		Images:      map[string]ImagePin{},
		Skills:      map[string]SkillPin{},
		Files:       map[string]string{},
		Packages:    map[string]PackagePin{},
	}
	out := map[string][]byte{}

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
				return nil, nil, fmt.Errorf("%s: %w", pkg, err)
			}
		}
		v, err := PickVersion(rng, versions, current, opt.Upgrade)
		if err != nil {
			return nil, nil, fmt.Errorf("agents.%s (%s): %w", a, pkg, err)
		}
		l.Agents[a] = AgentPin{Range: rng, Package: pkg, Version: v}
	}

	for _, name := range keys(t.MCP) {
		m := t.MCP[name]
		switch m.Kind() {
		case "command":
			p := path.Clean(m.Command)
			h, err := HashFile(fsys, p)
			if err != nil {
				return nil, nil, err
			}
			l.Files[p] = h
			continue
		case "package":
			if err := pinPackage(l, out, name, m.Package, fsys, prev, res, opt.Upgrade); err != nil {
				return nil, nil, err
			}
			continue
		case "url":
			continue
		}
		pin, err := pinImage("mcp:"+name, m.Image, prev, res, opt.Upgrade)
		if err != nil {
			return nil, nil, fmt.Errorf("mcp.%s %w", name, err)
		}
		l.Images["mcp:"+name] = pin
	}

	for _, name := range keys(t.Services) {
		pin, err := pinImage("service:"+name, t.Services[name].Image, prev, res, opt.Upgrade)
		if err != nil {
			return nil, nil, fmt.Errorf("services.%s %w", name, err)
		}
		l.Images["service:"+name] = pin
	}

	if t.Runtime.Base != "" {
		pin, err := pinRuntime(t.Runtime, prev, res, opt)
		if err != nil {
			return nil, nil, err
		}
		l.Images["runtime"] = pin
	}

	for _, h := range t.Hooks.PreTool {
		p := path.Clean(h.Run)
		sum, err := HashFile(fsys, p)
		if err != nil {
			return nil, nil, err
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
				return nil, nil, err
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
			return nil, nil, err
		}
		commit, h, err := res.Git(url, ref)
		if err != nil {
			return nil, nil, fmt.Errorf("skill %s: %w", s, err)
		}
		l.Skills[s] = SkillPin{Commit: commit, SHA256: h}
	}
	return l, out, nil
}

// pinImage pins ref under key: an inline digest wins, then the previous pin while the reference
// is unchanged (no network), else the registry's digest.
func pinImage(key, ref string, prev *Lock, res Resolvers, upgrade bool) (ImagePin, error) {
	pin := ImagePin{Ref: ref}
	switch {
	case strings.Contains(ref, "@sha256:"):
		pin.Digest = ref[strings.LastIndex(ref, "@")+1:]
		if !digestRe.MatchString(pin.Digest) {
			return pin, fmt.Errorf("image %s: malformed sha256 digest", ref)
		}
	case !upgrade && prev.Images[key].Ref == ref && prev.Images[key].Digest != "":
		pin.Digest = prev.Images[key].Digest
	default:
		d, err := res.Digest(ref)
		if err != nil {
			return pin, fmt.Errorf("image %s: %w", ref, err)
		}
		pin.Digest = d
	}
	return pin, nil
}

func satisfies(rng, v string) bool {
	_, err := PickVersion(rng, nil, v, false)
	return err == nil
}

// pinPackage keeps the previous pin while the declaration is unchanged and its lockfiles are
// intact; otherwise it resolves the package and returns fresh lockfiles in out.
func pinPackage(l *Lock, out map[string][]byte, name, decl string, fsys fs.FS, prev *Lock, res Resolvers, upgrade bool) error {
	p, err := spec.ParsePackage(decl)
	if err != nil {
		return fmt.Errorf("mcp.%s: %w", name, err)
	}
	key, dir := "mcp:"+name, LockDir(name)
	if old, ok := prev.Packages[key]; ok && !upgrade && old.Package == decl {
		intact := true
		for _, f := range LockFiles(p.Eco) {
			fp := dir + "/" + f
			if h, err := HashFile(fsys, fp); err != nil || h != prev.Files[fp] {
				intact = false
			}
		}
		if intact {
			l.Packages[key] = old
			for _, f := range LockFiles(p.Eco) {
				l.Files[dir+"/"+f] = prev.Files[dir+"/"+f]
			}
			return nil
		}
	}
	if res.Package == nil {
		return fmt.Errorf("mcp.%s: no package resolver", name)
	}
	v, files, err := res.Package(p)
	if err != nil {
		return fmt.Errorf("mcp.%s (%s): %w", name, decl, err)
	}
	for _, f := range LockFiles(p.Eco) {
		b, ok := files[f]
		if !ok {
			return fmt.Errorf("mcp.%s: resolver returned no %s", name, f)
		}
		out[dir+"/"+f] = b
		l.Files[dir+"/"+f] = HashBytes(b)
	}
	l.Packages[key] = PackagePin{Package: decl, Version: v}
	return nil
}
