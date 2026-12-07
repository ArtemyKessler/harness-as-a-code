package importer

import (
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

func reportFor(t *testing.T, extra ...Server) Report {
	t.Helper()
	in := pipeline(t)
	var ts []Translated
	for _, s := range extra {
		ts = append(ts, Translate(s))
	}
	m := Merge(ts, Defaults{})
	in.Servers = append(in.Servers, m.Servers...)
	return NewReport(ReportInput{Servers: in.Servers, Notes: append(m.Notes, Note{Text: "хук PostToolUse не переносится"}, Note{Text: "dup объединён", Carried: true}),
		Violations: []spec.Violation{{Rule: "policy.unprotected-source", Path: "mcp.x.command", Msg: "move it"}},
		Inert:      []string{".mcp.json", ".claude/settings.json", ".codex/config.toml"}})
}

func TestReportSections(t *testing.T) {
	md := string(reportFor(t).Markdown())
	last := -1
	for _, h := range []string{"## Перенесено", "## Перенесено с оговорками", "## Не перенесено", "## Секреты: куда положить значения",
		"## Проверка черновиков", "## Файлы, которые в песочнице больше не действуют", "## Дальше"} {
		i := strings.Index(md, h+"\n")
		if i <= last {
			t.Fatalf("heading %q missing or out of order in:\n%s", h, md)
		}
		last = i
	}
	if !strings.Contains(md, "policy.unprotected-source") || !strings.Contains(md, "PostToolUse") || !strings.Contains(md, "dup объединён") {
		t.Fatalf("content:\n%s", md)
	}
	empty := string(NewReport(ReportInput{}).Markdown())
	if !strings.Contains(empty, "## Проверка черновиков\n\nнет") {
		t.Fatalf("empty section:\n%s", empty)
	}
}

func TestReportSecretsCommands(t *testing.T) {
	md := string(reportFor(t).Markdown())
	for _, s := range []string{"security add-generic-password -s hac -a NOTES_API_KEY -w", "secret-tool store --label='hac NOTES_API_KEY' service hac account NOTES_API_KEY",
		"GITHUB_TOKEN"} {
		if !strings.Contains(md, s) {
			t.Errorf("no %q in:\n%s", s, md)
		}
	}
}

func TestReportInert(t *testing.T) {
	md := string(reportFor(t).Markdown())
	if !strings.Contains(md, "- .mcp.json") || !strings.Contains(md, "SessionStart") || !strings.Contains(md, "HAC_ALLOW_HOST") {
		t.Fatalf("inert:\n%s", md)
	}
}

func TestReportNextSteps(t *testing.T) {
	r := reportFor(t)
	steps := strings.Join(r.NextSteps, "\n")
	for _, s := range []string{"hac lock", "hac plan", "hac up", "hac mcp login claude-code linear", "hac egress suggest"} {
		if !strings.Contains(steps, s) {
			t.Errorf("no %q in %q", s, steps)
		}
	}
	if n := strings.Count(r.Summary(), "\n"); n > 15 {
		t.Errorf("summary has %d lines", n)
	}
}

// Review Focus 1.
func TestReportNoSecretValues(t *testing.T) {
	r := reportFor(t,
		Server{Name: "lit", Origin: Origin{File: "~/.claude.json", Key: "lit", Layer: Personal}, Type: "stdio", Command: "npx",
			Args: []string{"-y", "pkg@1.0.0", "--token", ghp}, Env: map[string]string{"FOO": "sk-ant-api03-abcdefghijklmnopqrstuvwxyz"}},
		Server{Name: "rem", Origin: Origin{File: ".mcp.json", Key: "rem"}, Type: "http", URL: "https://u:pw-literal-123456789@x.example/mcp"})
	out := string(r.Markdown()) + r.Summary()
	for _, lit := range []string{ghp, "sk-ant-api03-abcdefghijklmnopqrstuvwxyz", "pw-literal-123456789", "nk-literal-value-123"} {
		if strings.Contains(out, lit) {
			t.Errorf("report contains %s", lit)
		}
	}
}
