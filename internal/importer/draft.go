package importer

import (
	"bytes"
	"fmt"
	"path"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Draft is what import writes.
type Draft struct {
	Team, Local []byte
	Files       map[string][]byte // harness/hooks/*, harness/local/*
	Notes       []Note
}

// Inputs are the results of the earlier steps.
type Inputs struct {
	Servers  []Placed
	Settings SettingsDraft
	Seed     []string
	Personal []PersonalFile    // chosen for copying
	Copy     map[string][]byte // ~/… file path → content, for the chosen PersonalFiles
	// dev services (plan 5c)
	Compose   ComposeDraft
	AppEnv    map[string]string // from the env template (SuggestEnv)
	EnvFile   string            // the env template AppEnv came from
	Generated []string          // from SuggestEnv; the compose draft's own come from Compose
}

// defaultEgress is the agent egress hac init writes.
var defaultEgress = []string{"api.anthropic.com", "api.openai.com"}

func str(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }

func flowSeq(vs []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, v := range vs {
		n.Content = append(n.Content, str(v))
	}
	return n
}

type mapping struct{ n *yaml.Node }

func newMap(flow bool) mapping {
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if flow {
		n.Style = yaml.FlowStyle
	}
	return mapping{n}
}

func (m mapping) add(key string, v *yaml.Node, comment string) {
	k := str(key)
	k.HeadComment = comment
	m.n.Content = append(m.n.Content, k, v)
}

func (m mapping) empty() bool { return len(m.n.Content) == 0 }

func flowMap(kv map[string]string) *yaml.Node {
	m := newMap(true)
	for _, k := range sortedKeys(kv) {
		m.add(k, str(kv[k]), "")
	}
	return m.n
}

func mcpNode(m spec.MCP) *yaml.Node {
	n := newMap(false)
	for _, f := range []struct{ k, v string }{{"image", m.Image}, {"command", m.Command}, {"package", m.Package}, {"url", m.URL}, {"auth", m.Auth}} {
		if f.v != "" {
			n.add(f.k, str(f.v), "")
		}
	}
	if len(m.Headers) > 0 {
		n.add("headers", flowMap(m.Headers), "")
	}
	if m.Bin != "" {
		n.add("bin", str(m.Bin), "")
	}
	if len(m.Args) > 0 {
		n.add("args", flowSeq(m.Args), "")
	}
	if len(m.Env) > 0 {
		n.add("env", flowMap(m.Env), "")
	}
	if len(m.Secrets) > 0 {
		n.add("secrets", flowSeq(m.Secrets), "")
	}
	nw := []string{}
	if m.Network != nil {
		nw = *m.Network
	}
	n.add("network", flowSeq(nw), "")
	if len(m.Mounts) > 0 {
		n.add("mounts", flowSeq(m.Mounts), "")
	}
	return n.n
}

func secretNode(s spec.SecretSource) *yaml.Node {
	n := newMap(true)
	switch {
	case s.Env != "":
		n.add("env", str(s.Env), "")
	case s.File != "":
		n.add("file", str(s.File), "")
	case s.Keychain != nil:
		k := newMap(true)
		k.add("service", str(s.Keychain.Service), "")
		k.add("account", str(s.Keychain.Account), "")
		n.add("keychain", k.n, "")
	}
	return n.n
}

// localPath is where a copied personal file goes: harness/local/<agent>/<path under the agent's home dir>.
func localPath(home, agent string) string {
	rel := strings.TrimPrefix(home, "~/")
	for _, d := range []string{".claude/", ".codex/", ".agents/"} {
		rel = strings.TrimPrefix(rel, d)
	}
	return path.Join("harness/local", agent, rel)
}

// Build writes the drafts (§5.5): each item with its source comment.
func Build(in Inputs) (Draft, error) {
	d := Draft{Files: map[string][]byte{}}
	team, local := newMap(false), newMap(false)
	team.add("version", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"}, "")
	local.add("version", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"}, "")

	agents := newMap(false)
	for _, a := range sortedKeys(in.Settings.Agents) {
		v := newMap(true)
		v.add("version", str(in.Settings.Agents[a].Version), "")
		agents.add(a, v.n, "")
	}
	team.add("agents", agents.n, "")
	nw := newMap(false)
	nw.add("egress", flowSeq(defaultEgress), "")
	if len(in.Settings.Registries) > 0 {
		nw.add("registries", flowSeq(in.Settings.Registries), "")
	}
	team.add("network", nw.n, "")

	tm, lm := newMap(false), newMap(false)
	secrets := map[string]SecretRef{}
	servers := slices.Clone(in.Servers)
	slices.SortFunc(servers, func(a, b Placed) int { return strings.Compare(a.Name, b.Name) })
	for _, p := range servers {
		target := tm
		if p.Layer == Personal {
			target = lm
		}
		target.add(p.Name, mcpNode(p.MCP), p.Comment)
		for _, s := range p.Secrets {
			if prev, ok := secrets[s.Name]; ok && (prev.Literal || s.Literal) && prev.Origin != s.Origin {
				d.Notes = append(d.Notes, Note{Origin: s.Origin, Text: fmt.Sprintf("секрет %s записан прямо и у %s (%s), и у %s (%s): имена секретов общие для всех серверов; если значения разные, переименуйте переменную у одного из серверов", s.Name, prev.Origin.Key, prev.Origin.File, s.Origin.Key, s.Origin.File)})
				continue
			}
			if prev, ok := secrets[s.Name]; ok && prev.Source != s.Source && !sameSource(prev.Source, s.Source) {
				d.Notes = append(d.Notes, Note{Origin: s.Origin, Text: fmt.Sprintf("секрет %s нужен нескольким серверам с разными источниками: взят источник из %s", s.Name, prev.Origin.File)})
				continue
			}
			if _, ok := secrets[s.Name]; !ok {
				secrets[s.Name] = s
			}
		}
	}
	if !tm.empty() {
		team.add("mcp", tm.n, "")
	}
	if !lm.empty() {
		local.add("mcp", lm.n, "")
	}

	perms := func(p spec.Permissions) *yaml.Node {
		m := newMap(false)
		if len(p.Allow) > 0 {
			m.add("allow", flowSeq(p.Allow), "")
		}
		if len(p.Deny) > 0 {
			m.add("deny", flowSeq(p.Deny), "")
		}
		if m.empty() {
			return nil
		}
		return m.n
	}
	if n := perms(in.Settings.Team); n != nil {
		team.add("permissions", n, "")
	}
	if n := perms(in.Settings.Personal); n != nil {
		local.add("permissions", n, "")
	}

	for _, l := range []Layer{Team, Personal} {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, h := range in.Settings.Hooks {
			if h.Layer != l {
				continue
			}
			r := newMap(true)
			r.add("match", str(h.Rule.Match), "")
			r.add("run", str(h.Rule.Run), "")
			r.n.HeadComment = h.Comment
			seq.Content = append(seq.Content, r.n)
			d.Files[h.Path] = h.Body
		}
		if len(seq.Content) > 0 {
			hm := newMap(false)
			hm.add("pre_tool", seq, "")
			layerMap(l, team, local).add("hooks", hm.n, "")
		}
		if ms := in.Settings.Model[l]; len(ms) > 0 {
			mm := newMap(false)
			for _, a := range sortedKeys(ms) {
				mm.add(a, str(ms[a]), in.Settings.Comments[fmt.Sprintf("%d:model.%s", l, a)])
			}
			layerMap(l, team, local).add("model", mm.n, "")
		}
	}

	if len(in.Seed) > 0 {
		ws := newMap(false)
		ws.add("seed", flowSeq(in.Seed), "")
		team.add("workspace", ws.n, "")
	}

	if len(in.Compose.Services) > 0 {
		sm := newMap(false)
		for _, n := range sortedKeys(in.Compose.Services) {
			sv := in.Compose.Services[n]
			m := newMap(false)
			m.add("image", str(sv.Image), "")
			if len(sv.Env) > 0 {
				m.add("env", flowMap(sv.Env), "")
			}
			if len(sv.Ready) > 0 {
				m.add("ready", flowSeq(sv.Ready), "")
			}
			if sv.Data != "" {
				m.add("data", str(sv.Data), "")
			}
			if len(sv.Forward) > 0 {
				m.add("forward", flowSeq(sv.Forward), "")
			}
			sm.add(n, m.n, fmt.Sprintf("from %s: %s", in.Compose.File, n))
		}
		team.add("services", sm.n, "")
	}
	if gen := slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(in.Compose.Generated), in.Generated...)))); len(gen) > 0 {
		team.add("generated", flowSeq(gen), "пароли сервисов песочницы: hac генерирует их при hac up")
	}
	if len(in.AppEnv) > 0 {
		am := newMap(false)
		for _, k := range sortedKeys(in.AppEnv) {
			am.add(k, str(in.AppEnv[k]), "from "+in.EnvFile+": "+k)
		}
		team.add("app_env", am.n, "")
	}

	if len(secrets) > 0 {
		sm := newMap(false)
		for _, name := range sortedKeys(secrets) {
			s := secrets[name]
			c := fmt.Sprintf("from %s: %s", s.Origin.File, s.Origin.Key)
			if s.Literal {
				c += "\nзначение было записано в источнике: положите его в keychain (см. hac-import-report.md)"
			}
			sm.add(name, secretNode(s.Source), c)
		}
		local.add("secrets", sm.n, "")
	}

	var instr, skills []string
	for _, pf := range in.Personal {
		dst := localPath(pf.Path, pf.Agent)
		copied := false
		for src, b := range in.Copy {
			if src == pf.Path || strings.HasPrefix(src, pf.Path+"/") {
				d.Files[path.Join(dst, strings.TrimPrefix(strings.TrimPrefix(src, pf.Path), "/"))] = b
				copied = true
			}
		}
		if !copied {
			continue
		}
		if pf.Kind == "skill" {
			skills = append(skills, "./"+dst)
		} else {
			instr = append(instr, "./"+dst)
		}
	}
	slices.Sort(instr)
	slices.Sort(skills)
	if len(instr) > 0 {
		local.add("instructions", flowSeq(instr), "from ~/ (личные инструкции, скопированы)")
	}
	if len(skills) > 0 {
		local.add("skills", flowSeq(skills), "from ~/ (личные skills, скопированы)")
	}

	var err error
	if d.Team, err = encode(team.n, "черновик hac import: проверьте и закоммитьте"); err != nil {
		return d, err
	}
	if d.Local, err = encode(local.n, "личный слой hac import (не коммитится)"); err != nil {
		return d, err
	}
	return d, nil
}

func sameSource(a, b spec.SecretSource) bool {
	if a.Env != b.Env || a.File != b.File || (a.Keychain == nil) != (b.Keychain == nil) {
		return false
	}
	return a.Keychain == nil || *a.Keychain == *b.Keychain
}

func layerMap(l Layer, team, local mapping) mapping {
	if l == Personal {
		return local
	}
	return team
}

func encode(n *yaml.Node, head string) ([]byte, error) {
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{n}, HeadComment: head}
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	if err := e.Encode(doc); err != nil {
		return nil, err
	}
	if err := e.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
