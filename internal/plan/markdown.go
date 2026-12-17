package plan

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

// Marker is the first line of the plan comment; hac ci comment finds its own comment by it.
const Marker = "<!-- hac-plan -->"

// NoChangesLine is the report's text when the environment does not change.
const NoChangesLine = "The agent environment does not change."

// MaxComment caps the report below GitHub's 65 536-character comment limit.
const MaxComment = 60000

// ReportMeta describes what a CI plan report compares.
type ReportMeta struct {
	Base, BaseRev string
	BaseNote      string // why the base side is empty, if it is
	LockBefore    string
	LockAfter     string
	HacVersion    string
	Limit         int // cut the report to this many bytes (MaxComment for a PR comment); 0 keeps it whole
}

// attention are change-key prefixes that alter what the agent may reach or run.
var attention = []string{"egress:", "registry:", "mcp-secret:", "mcp-mount:", "mcp:", "auth:", "allow:", "deny:",
	"autonomy", "hook:", "agent-env:", "exec-secret:", "pin:image:runtime"}

func needsAttention(key string) bool {
	return slices.ContainsFunc(attention, func(p string) bool { return strings.HasPrefix(key, p) })
}

var mdEscaper = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "<", "&lt;", ">", "&gt;", "|", `\|`, "[", `\[`, "]", `\]`, "\n", " ", "\r", " ")

func mdEscape(s string) string { return mdEscaper.Replace(s) }

func mdLine(c Change) string {
	line := marks[c.Kind] + " " + mdEscape(c.Key)
	switch c.Kind {
	case "added":
		if c.New != "" {
			line += " = " + mdEscape(c.New)
		}
	case "removed":
		if c.Old != "" {
			line += " (was " + mdEscape(c.Old) + ")"
		}
	case "changed":
		line += ": " + mdEscape(c.Old) + " → " + mdEscape(c.New)
	}
	if c.Local {
		line += " (personal layer)"
	}
	return "- " + line + "\n"
}

// FormatMarkdown writes the PR comment: attention-worthy changes first, the rest grouped by
// section in <details>, capped at MaxComment characters.
func FormatMarkdown(w io.Writer, changes []Change, s Snapshot, m ReportMeta) error {
	var b strings.Builder
	b.WriteString(Marker + "\n### hac plan\n\n")
	if m.BaseNote != "" {
		fmt.Fprintf(&b, "> %s\n\n", mdEscape(m.BaseNote))
	}
	fmt.Fprintf(&b, "Compared with `%s` (%s).\n\n", strings.ReplaceAll(m.Base, "`", ""), short(m.BaseRev))
	var att, rest []Change
	for _, c := range changes {
		if needsAttention(c.Key) {
			att = append(att, c)
		} else {
			rest = append(rest, c)
		}
	}
	if len(changes) == 0 {
		b.WriteString(NoChangesLine + "\n\n")
	}
	if len(att) > 0 {
		b.WriteString("#### Needs attention\n\n")
		for _, c := range att {
			b.WriteString(mdLine(c))
		}
		b.WriteString("\n")
	}
	if len(rest) > 0 {
		b.WriteString("#### Other changes\n\n")
		var sections []string
		group := map[string][]Change{}
		for _, c := range rest {
			sec, _, _ := strings.Cut(c.Key, ":")
			if _, ok := group[sec]; !ok {
				sections = append(sections, sec)
			}
			group[sec] = append(group[sec], c)
		}
		for _, sec := range sections {
			fmt.Fprintf(&b, "<details><summary>%s (%d)</summary>\n\n", mdEscape(sec), len(group[sec]))
			for _, c := range group[sec] {
				b.WriteString(mdLine(c))
			}
			b.WriteString("\n</details>\n\n")
		}
	}
	for _, wr := range s.Warnings {
		fmt.Fprintf(&b, "> warning: %s: %s: %s\n", mdEscape(wr.Agent), mdEscape(wr.Feature), mdEscape(wr.Msg))
	}
	footer := fmt.Sprintf("\n---\nharness.lock %s → %s · hac %s\n", short(m.LockBefore), short(m.LockAfter), mdEscape(m.HacVersion))
	body := b.String()
	if m.Limit > 0 && len(body)+len(footer) > m.Limit {
		const note = "\n… truncated, full report in the job artifact\n"
		cut := m.Limit - len(footer) - len(note)
		if i := strings.LastIndex(body[:cut], "\n"); i > 0 {
			cut = i + 1
		}
		body = body[:cut] + note
		if strings.Count(body, "<details>") > strings.Count(body, "</details>") {
			body += "\n</details>\n"
		}
	}
	_, err := io.WriteString(w, body+footer)
	return err
}

func short(h string) string {
	h = strings.TrimPrefix(h, "sha256:")
	if h == "" {
		return "none"
	}
	if len(h) > 12 {
		h = h[:12]
	}
	return h
}
