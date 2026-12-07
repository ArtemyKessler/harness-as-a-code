package importer

import (
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// HookFile is a pre_tool hook script written by import.
type HookFile struct {
	Path    string // harness/hooks/pre_tool-<n>.sh (team) or harness/local/hooks/pre_tool-<n>.sh (personal)
	Body    []byte
	Rule    spec.HookRule
	Layer   Layer
	Comment string
}

// AgentVersions maps an agent to its version range ("2.x"); "" = unknown.
type AgentVersions map[string]string

// SettingsDraft is everything but MCP servers.
type SettingsDraft struct {
	Team, Personal spec.Permissions
	Hooks          []HookFile
	Model          map[Layer]map[string]string
	Registries     []string
	Agents         map[string]spec.Agent
	Notes          []Note
	Comments       map[string]string // draft path → source comment
}

// defaultAgents are the versions hac init writes.
var defaultAgents = map[string]string{"claude-code": "2.x", "codex": "0.x"}

// registryMarkers map repository files to the registries their ecosystem needs (§5.3).
var registryMarkers = []struct {
	match func(base string) bool
	hosts []string
}{
	{func(b string) bool { return b == "package-lock.json" || b == "pnpm-lock.yaml" || b == "yarn.lock" }, []string{"registry.npmjs.org"}},
	{func(b string) bool { return b == "go.mod" }, []string{"proxy.golang.org"}},
	{func(b string) bool {
		return b == "pyproject.toml" || (strings.HasPrefix(b, "requirements") && strings.HasSuffix(b, ".txt"))
	}, []string{"pypi.org", "files.pythonhosted.org"}},
	{func(b string) bool { return b == "Cargo.toml" }, []string{"index.crates.io", "static.crates.io"}},
}

func registries(repo fs.FS) []string {
	var out []string
	check := func(p string) {
		for _, m := range registryMarkers {
			if m.match(path.Base(p)) {
				out = append(out, m.hosts...)
			}
		}
	}
	top, _ := fs.ReadDir(repo, ".")
	for _, e := range top {
		if !e.IsDir() {
			check(e.Name())
			continue
		}
		if strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" {
			continue
		}
		sub, _ := fs.ReadDir(repo, e.Name())
		for _, s := range sub {
			if !s.IsDir() {
				check(path.Join(e.Name(), s.Name()))
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ConvertSettings translates permissions, hooks, models, registries and agent versions (§5.3).
func ConvertSettings(src Sources, servers []Placed, repo fs.FS, versions AgentVersions) SettingsDraft {
	d := SettingsDraft{Model: map[Layer]map[string]string{}, Agents: map[string]spec.Agent{}, Comments: map[string]string{}}
	note := func(o Origin, format string, a ...any) {
		d.Notes = append(d.Notes, Note{Origin: o, Text: fmt.Sprintf(format, a...)})
	}

	layerOf := map[string]Placed{}
	for _, p := range servers {
		layerOf[p.Name] = p
	}
	secretRule := func(o Origin, kind string) {
		note(o, "%s из %s содержит значение, похожее на секрет, и не перенесено (значение здесь не показано): перепишите правило без него", kind, o.File)
	}
	clean := func(rules []string, kind string, l Layer) []string {
		var out []string
		for _, r := range rules {
			if hasSecret(r) {
				secretRule(Origin{File: layerFile(l), Layer: l}, kind)
				continue
			}
			out = append(out, r)
		}
		return out
	}
	src.Team.Allow, src.Team.Deny = clean(src.Team.Allow, "разрешение", Team), clean(src.Team.Deny, "запрет", Team)
	src.Personal.Allow, src.Personal.Deny = clean(src.Personal.Allow, "разрешение", Personal), clean(src.Personal.Deny, "запрет", Personal)
	for _, a := range src.Team.Allow {
		if policy.WildcardExec(a) {
			note(Origin{Layer: Team}, "разрешение %s позволяет выполнять что угодно: validate его не пропустит, сузьте правило", a)
		}
		d.Team.Allow = append(d.Team.Allow, a)
	}
	d.Team.Deny = append(d.Team.Deny, src.Team.Deny...)
	for _, a := range src.Personal.Allow {
		name, isMCP := "", false
		if rest, ok := strings.CutPrefix(a, "mcp__"); ok {
			name, _, _ = strings.Cut(rest, "__")
			isMCP = true
		}
		p, known := layerOf[name]
		switch {
		case isMCP && known && p.Layer == Personal:
			d.Personal.Allow = append(d.Personal.Allow, a)
		case isMCP && known && p.Moved:
			d.Team.Allow = append(d.Team.Allow, a) // follows its server into the team draft
		default:
			note(Origin{Layer: Personal}, "личное разрешение %s не перенесено: личный слой разрешает только инструменты своих MCP", a)
		}
	}
	d.Personal.Deny = append(d.Personal.Deny, src.Personal.Deny...)
	for _, a := range append(slices.Clone(src.Team.Ask), src.Personal.Ask...) {
		note(Origin{}, "ask %s не переносится: в песочнице агент работает без подтверждений; при необходимости добавьте в deny", a)
	}

	for _, l := range []Layer{Team, Personal} {
		st := src.Team
		dir := "harness/hooks"
		if l == Personal {
			st, dir = src.Personal, "harness/local/hooks"
		}
		n := 0
		for _, h := range st.Hooks {
			if hasSecret(h.Command) {
				d.Notes = append(d.Notes, Note{Origin: h.Origin, Text: fmt.Sprintf("хук %s из %s содержит значение, похожее на секрет, и не перенесён (команда здесь не показана)", h.Event, h.Origin.File)})
				continue
			}
			n++
			p := fmt.Sprintf("%s/pre_tool-%d.sh", dir, n)
			m := h.Matcher
			if m == "" {
				m = "*"
			}
			d.Hooks = append(d.Hooks, HookFile{Path: p, Body: []byte("#!/bin/sh\n" + h.Command + "\n"), Layer: l,
				Rule: spec.HookRule{Match: m, Run: "./" + p}, Comment: fmt.Sprintf("from %s: %s", h.Origin.File, h.Origin.Key)})
		}
		for _, k := range sortedKeys(st.Model) {
			if d.Model[l] == nil {
				d.Model[l] = map[string]string{}
			}
			d.Model[l][k] = st.Model[k]
			if o, ok := st.Origin["model."+k]; ok {
				d.Comments[fmt.Sprintf("%d:model.%s", l, k)] = fmt.Sprintf("from %s: %s", o.File, o.Key)
			}
		}
		if len(st.Env) > 0 {
			note(Origin{Layer: l}, "env из настроек агента (%s) не переносится: переменные окружения приложения — этап 5c", strings.Join(sortedKeys(st.Env), ", "))
		}
		d.Notes = append(d.Notes, st.Other...)
	}

	d.Registries = registries(repo)
	for _, a := range spec.SupportedAgents {
		v := versions[a]
		if v == "" {
			v = defaultAgents[a]
			d.Notes = append(d.Notes, Note{Text: fmt.Sprintf("версия %s не проверена (нет CLI на хосте и ответа реестра): взята %s", a, v), Carried: true})
		}
		d.Agents[a] = spec.Agent{Version: v}
	}
	return d
}
