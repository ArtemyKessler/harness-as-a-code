package importer

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Placed is a server in its draft layer.
type Placed struct {
	Translated
	Layer   Layer
	Comment string // "from .mcp.json: github" or "from ~/.claude.json (personal): github"
	Moved   bool   // a personal source placed in the team draft
}

// Merged is the result of merging every source's servers.
type Merged struct {
	Servers []Placed
	Notes   []Note // conflicts, renames, skips
}

// rank orders sources: project, then Claude user config, then Codex user config (§5.2).
func rank(o Origin) int {
	switch {
	case !strings.HasPrefix(o.File, "~/"):
		return 0
	case strings.HasPrefix(o.File, "~/.claude"):
		return 1
	default:
		return 2
	}
}

func comment(o Origin, moved bool) string {
	if moved {
		return fmt.Sprintf("from %s (personal): %s", o.File, o.Key)
	}
	return fmt.Sprintf("from %s: %s", o.File, o.Key)
}

// differences names the fields in which two translations of one server differ.
func differences(a, b spec.MCP) []string {
	var d []string
	for _, f := range []struct {
		name string
		x, y any
	}{{"package", a.Package, b.Package}, {"image", a.Image, b.Image}, {"command", a.Command, b.Command}, {"url", a.URL, b.URL},
		{"args", a.Args, b.Args}, {"env", a.Env, b.Env}, {"headers", a.Headers, b.Headers}, {"secrets", a.Secrets, b.Secrets}} {
		if !reflect.DeepEqual(f.x, f.y) {
			d = append(d, f.name)
		}
	}
	return d
}

// validName turns a source name into an MCP name hac accepts.
func validName(n string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(n) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.TrimRight(b.String(), "-")
	if len(s) > 36 {
		s = strings.TrimRight(s[:36], "-")
	}
	if s == "" {
		s = "mcp"
	}
	if s == render.HarnessMCP {
		s += "-mcp"
	}
	return s
}

// Merge merges servers across sources and places each in a layer (§5.2).
func Merge(ts []Translated, ask Asker) Merged {
	var m Merged
	note := func(o Origin, format string, a ...any) {
		m.Notes = append(m.Notes, Note{Origin: o, Text: fmt.Sprintf(format, a...)})
	}
	carried := func(o Origin, format string, a ...any) {
		m.Notes = append(m.Notes, Note{Origin: o, Text: fmt.Sprintf(format, a...), Carried: true})
	}
	order := slices.Clone(ts)
	sort.SliceStable(order, func(i, j int) bool { return rank(order[i].Origin) < rank(order[j].Origin) })

	var kept []Translated
	byKey := map[string]int{}
	byName := map[string]int{}
	for _, t := range order {
		if t.Skipped != "" {
			note(t.Origin, "%s (%s) не перенесён: %s", t.Name, t.Origin.File, t.Skipped)
			continue
		}
		if i, ok := byKey[t.MergeKey]; ok {
			w := kept[i]
			if d := differences(w.MCP, t.MCP); len(d) > 0 {
				carried(t.Origin, "%s (%s) объединён с %s (%s); взята версия из %s, отличались: %s", t.Name, t.Origin.File, w.Name, w.Origin.File, w.Origin.File, strings.Join(d, ", "))
			} else {
				carried(t.Origin, "%s (%s) совпадает с %s (%s) и объединён с ним", t.Name, t.Origin.File, w.Name, w.Origin.File)
			}
			continue
		}
		if i, ok := byName[t.Name]; ok {
			w := kept[i]
			what := t.MCP.Package + t.MCP.Image + t.MCP.Command + t.MCP.URL
			note(t.Origin, "%s (%s, %s) не перенесён: имя занято сервером из %s", t.Name, t.Origin.File, what, w.Origin.File)
			continue
		}
		byKey[t.MergeKey], byName[t.Name] = len(kept), len(kept)
		kept = append(kept, t)
	}

	used := map[string]bool{}
	for _, t := range kept {
		if _, err := spec.MCPServiceName(t.Name); err == nil && t.Name != render.HarnessMCP {
			used[t.Name] = true
		}
	}
	for _, t := range kept {
		name := t.Name
		if _, err := spec.MCPServiceName(name); err != nil || name == render.HarnessMCP {
			base := validName(name)
			name = base
			for i := 2; used[name]; i++ {
				name = fmt.Sprintf("%s-%d", base, i)
			}
			used[name] = true
			carried(t.Origin, "сервер %q (%s) переименован в %s: имена MCP — строчные буквы, цифры и -", t.Name, t.Origin.File, name)
		}
		p := Placed{Translated: t, Layer: t.Origin.Layer}
		p.Name = name
		if p.Layer == Personal && (len(t.Secrets) > 0 || t.MCP.Auth == spec.AuthOAuth) {
			why := "секрет"
			if t.MCP.Auth == spec.AuthOAuth {
				why = "OAuth"
			}
			q := fmt.Sprintf("Сервер %s из %s требует %s. В личном слое это не пройдёт validate. Перенести в командный черновик?", t.Name, t.Origin.File, why)
			if ask.Choose(q, []string{"в команду", "пропустить"}, 0) != 0 {
				note(t.Origin, "%s (%s) пропущен по вашему выбору: личному серверу с секретом или OAuth нужен командный слой", t.Name, t.Origin.File)
				continue
			}
			p.Layer, p.Moved = Team, true
		}
		p.Comment = comment(t.Origin, p.Moved)
		m.Servers = append(m.Servers, p)
	}
	return m
}
