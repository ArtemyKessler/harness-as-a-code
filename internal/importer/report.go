package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// ReportFile is the report import writes in the repository root.
const ReportFile = "hac-import-report.md"

// Report is the import report (§5.5).
type Report struct {
	Moved, Caveats, NotMoved []string
	Secrets                  []SecretRef
	Violations               []spec.Violation
	Inert                    []string
	NextSteps                []string
}

// ReportInput is what the report is made of.
type ReportInput struct {
	Servers    []Placed
	Notes      []Note
	Violations []spec.Violation
	Inert      []string // source files that no longer act inside the sandbox
}

func layerFile(l Layer) string {
	if l == Personal {
		return "harness.local.yaml"
	}
	return "harness.yaml"
}

// NewReport sorts servers and notes into the report sections and works out the next steps.
func NewReport(in ReportInput) Report {
	var r Report
	seen := map[string]bool{}
	oauth, unknownNet := []string{}, false
	for _, p := range in.Servers {
		line := fmt.Sprintf("%s → %s (%s)", p.Name, layerFile(p.Layer), p.Comment)
		cv := append([]string(nil), p.Caveats...)
		if p.Moved {
			cv = append(cv, "личный сервер перенесён в командный черновик: ему нужен секрет или OAuth")
		}
		if len(cv) == 0 {
			r.Moved = append(r.Moved, line)
		} else {
			r.Caveats = append(r.Caveats, line+": "+strings.Join(cv, "; "))
		}
		for _, s := range p.Secrets {
			if !seen[s.Name] {
				seen[s.Name] = true
				r.Secrets = append(r.Secrets, s)
			}
		}
		if p.MCP.Auth == spec.AuthOAuth {
			oauth = append(oauth, p.Name)
		}
		for _, c := range p.Caveats {
			if strings.Contains(c, "hac egress suggest") {
				unknownNet = true
			}
		}
	}
	for _, n := range in.Notes {
		if n.Carried {
			r.Caveats = append(r.Caveats, n.Text)
		} else {
			r.NotMoved = append(r.NotMoved, n.Text)
		}
	}
	r.Violations = in.Violations
	r.Inert = in.Inert
	r.NextSteps = []string{
		"проверьте черновики и отчёт, положите значения секретов в источники (раздел выше)",
		"hac lock — закрепить версии агентов, образов и пакетов MCP",
		"hac plan — посмотреть, что получится",
		"hac up — поднять песочницу",
	}
	for _, n := range oauth {
		r.NextSteps = append(r.NextSteps, fmt.Sprintf("hac mcp login claude-code %s и hac mcp login codex %s — войти в удалённый MCP", n, n))
	}
	if unknownNet {
		r.NextSteps = append(r.NextSteps, "после первой сессии hac egress suggest — какие хосты MCP запросили и получили отказ")
	}
	r.NextSteps = append(r.NextSteps, "закоммитьте harness.yaml, harness.lock и harness/ одним PR (harness.local.yaml и harness/local/ не коммитятся)")
	return r
}

// guardJSON is the hac init host guard in agent settings form.
func guardJSON() string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	_ = e.Encode(map[string]any{"hooks": map[string]any{"SessionStart": []any{map[string]any{
		"hooks": []any{map[string]string{"type": "command", "command": render.GuardCommand}}}}}})
	return strings.TrimSpace(b.String())
}

func list(b *bytes.Buffer, items []string) {
	if len(items) == 0 {
		b.WriteString("нет\n")
		return
	}
	for _, it := range items {
		fmt.Fprintf(b, "- %s\n", it)
	}
}

// Markdown renders the report file.
func (r Report) Markdown() []byte {
	var b bytes.Buffer
	b.WriteString("# Отчёт hac import\n\nИсходные файлы не изменены. Черновики: harness.yaml (командный слой), harness.local.yaml (личный, не коммитится).\n\n")
	b.WriteString("## Перенесено\n\n")
	list(&b, r.Moved)
	b.WriteString("\n## Перенесено с оговорками\n\n")
	list(&b, r.Caveats)
	b.WriteString("\n## Не перенесено\n\n")
	list(&b, r.NotMoved)
	b.WriteString("\n## Секреты: куда положить значения\n\n")
	if len(r.Secrets) == 0 {
		b.WriteString("нет\n")
	}
	for _, s := range r.Secrets {
		switch {
		case s.Source.Env != "":
			fmt.Fprintf(&b, "- %s (%s): задайте переменную окружения %s перед hac up\n", s.Name, s.Origin.File, s.Source.Env)
		case s.Source.Keychain != nil:
			k := s.Source.Keychain
			fmt.Fprintf(&b, "- %s (%s): значение было записано в источнике прямо; положите его в keychain и удалите из источника:\n", s.Name, s.Origin.File)
			fmt.Fprintf(&b, "  - macOS: `security add-generic-password -s %s -a %s -w`\n", k.Service, k.Account)
			fmt.Fprintf(&b, "  - Linux: `secret-tool store --label='hac %s' service %s account %s`\n", k.Account, k.Service, k.Account)
		}
	}
	b.WriteString("\n## Проверка черновиков\n\n")
	if len(r.Violations) == 0 {
		b.WriteString("нет\n")
	}
	for _, v := range r.Violations {
		fmt.Fprintf(&b, "- %s %s: %s\n", v.Rule, v.Path, v.Msg)
	}
	b.WriteString("\n## Файлы, которые в песочнице больше не действуют\n\n")
	list(&b, r.Inert)
	if len(r.Inert) > 0 {
		b.WriteString("\nВ песочнице агенты читают только конфигурацию, которую собирает hac. Удалите эти файлы в том же PR. " +
			"Чтобы агент не запускался на хосте мимо песочницы, оставьте в .claude/settings.json и .codex/hooks.json только хук hac " +
			"(аварийный обход: HAC_ALLOW_HOST=1):\n\n```json\n" + guardJSON() + "\n```\n")
	}
	b.WriteString("\n## Дальше\n\n")
	for i, s := range r.NextSteps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, s)
	}
	return b.Bytes()
}

// Summary is the short terminal version.
func (r Report) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "перенесено: %d, с оговорками: %d, не перенесено: %d\n", len(r.Moved), len(r.Caveats), len(r.NotMoved))
	fmt.Fprintf(&b, "секретов, которым нужен источник: %d\n", len(r.Secrets))
	if len(r.Violations) > 0 {
		fmt.Fprintf(&b, "черновики не проходят validate: %d нарушений (см. отчёт)\n", len(r.Violations))
	}
	b.WriteString("дальше:\n")
	steps := r.NextSteps
	if len(steps) > 8 {
		steps = steps[:8]
	}
	for i, s := range steps {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, s)
	}
	return b.String()
}
