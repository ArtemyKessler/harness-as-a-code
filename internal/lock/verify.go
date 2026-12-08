package lock

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
	"github.com/ArtemyKessler/harness-as-a-code/internal/version"
)

// Verify checks offline that the team layer, the repository files and l agree.
func Verify(r *spec.Resolved, fsys fs.FS, l *Lock, hacVersion string) (vs []spec.Violation, warns []string) {
	add := func(rule, p, msg string) { vs = append(vs, spec.Violation{Rule: rule, Path: p, Msg: msg}) }
	stale := func(p, msg string) { add("lock.stale", p, msg+"; run hac lock") }
	vs = append(vs, l.Check()...)

	if hacVersion == "dev" {
		warns = append(warns, "hac is a dev build; lock version not checked")
	} else if l.Hac == "dev" {
		warns = append(warns, "harness.lock was written by a dev build of hac; re-run hac lock with a release build")
	} else if err := version.Compatible(l.Hac, hacVersion); err != nil {
		add("lock.hac-version", "hac", err.Error())
	}

	t := r.Team
	for _, a := range keys(t.Agents) {
		pin, ok := l.Agents[a]
		switch {
		case !ok:
			stale("agents."+a, "agent is not locked")
		case pin.Package != AgentPackages[a]:
			stale("agents."+a, fmt.Sprintf("lock installs %s, expected %s", pin.Package, AgentPackages[a]))
		case pin.Range != t.Agents[a].Version:
			stale("agents."+a, fmt.Sprintf("lock has range %s, declaration %s", pin.Range, t.Agents[a].Version))
		case !satisfies(pin.Range, pin.Version):
			stale("agents."+a, fmt.Sprintf("locked %s does not satisfy %s", pin.Version, pin.Range))
		}
	}
	for _, a := range keys(l.Agents) {
		if _, ok := t.Agents[a]; !ok {
			stale("agents."+a, "locked agent is no longer declared")
		}
	}

	files := map[string]bool{}  // expected entries of l.Files, value: is tree
	images := map[string]bool{} // expected keys of l.Images
	pkgs := map[string]bool{}   // expected keys of l.Packages
	for _, name := range keys(t.MCP) {
		m := t.MCP[name]
		switch m.Kind() {
		case "command":
			files[path.Clean(m.Command)] = false
			continue
		case "url":
			continue
		case "package":
			key := "mcp:" + name
			pkgs[key] = true
			pin, ok := l.Packages[key]
			switch {
			case !ok:
				stale("mcp."+name, "package is not locked")
			case pin.Package != m.Package:
				stale("mcp."+name, fmt.Sprintf("lock has %s, declaration %s", pin.Package, m.Package))
			}
			if p, err := spec.ParsePackage(m.Package); err == nil {
				for _, f := range LockFiles(p.Eco) {
					files[LockDir(name)+"/"+f] = false
				}
			}
			continue
		}
		key := "mcp:" + name
		images[key] = true
		pin, ok := l.Images[key]
		switch {
		case !ok:
			stale("mcp."+name, "image is not locked")
		case pin.Ref != m.Image:
			stale("mcp."+name, fmt.Sprintf("lock has %s, declaration %s", pin.Ref, m.Image))
		case strings.Contains(m.Image, "@sha256:") && !strings.HasSuffix(m.Image, "@"+pin.Digest):
			stale("mcp."+name, "locked digest differs from the declared one")
		}
	}
	for _, name := range keys(t.Services) {
		key, ref := "service:"+name, t.Services[name].Image
		images[key] = true
		pin, ok := l.Images[key]
		switch {
		case !ok:
			stale("services."+name, "image is not locked")
		case pin.Ref != ref:
			stale("services."+name, fmt.Sprintf("lock has %s, declaration %s", pin.Ref, ref))
		case strings.Contains(ref, "@sha256:") && !strings.HasSuffix(ref, "@"+pin.Digest):
			stale("services."+name, "locked digest differs from the declared one")
		}
	}
	if t.Runtime.Base != "" {
		images["runtime"] = true
		p := path.Clean(t.Runtime.Base)
		pin, ok := l.Images["runtime"]
		if !ok || pin.Ref != p {
			stale("runtime.base", "runtime image is not locked")
		} else {
			if h, err := HashFile(fsys, p); err != nil || h != pin.Dockerfile {
				add("lock.hash-mismatch", p, "Dockerfile changed since hac lock")
			}
			if pin.Digest == "" {
				warns = append(warns, "runtime image not built yet (CI builds it, plan 6)")
			}
		}
	}
	for _, k := range keys(l.Packages) {
		if !pkgs[k] {
			stale("packages."+k, "locked package is no longer declared")
		}
	}
	for _, k := range keys(l.Images) {
		if !images[k] {
			stale("images."+k, "locked image is no longer declared")
		}
	}

	for _, h := range t.Hooks.PreTool {
		files[path.Clean(h.Run)] = false
	}
	remote := map[string]bool{}
	for _, s := range r.Expanded.Skills {
		if r.Origin["skill:"+s] != spec.LayerTeam {
			continue
		}
		if spec.IsRemote(s) {
			remote[s] = true
			if _, ok := l.Skills[s]; !ok {
				stale("skills", s+" is not locked")
			}
			continue
		}
		files[s] = true
	}
	for _, k := range keys(l.Skills) {
		if !remote[k] {
			stale("skills", k+" is locked but no longer declared")
		}
	}

	for _, p := range keys(files) {
		want, ok := l.Files[p]
		if !ok {
			stale("files."+p, "file is not locked")
			continue
		}
		hash := HashFile
		if files[p] {
			hash = HashTree
		}
		if got, err := hash(fsys, p); err != nil || got != want {
			add("lock.hash-mismatch", p, "changed since hac lock")
		}
	}
	for _, p := range keys(l.Files) {
		if _, ok := files[p]; !ok {
			stale("files."+p, "locked file is no longer referenced")
		}
	}
	return vs, warns
}
