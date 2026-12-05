package codex

import (
	"fmt"
	"strconv"
	"strings"
)

// Pattern converts a Claude-style "Bash(<cmd>)" or "Bash(<cmd>:*)" permission into a Codex
// prefix_rule pattern. ok=false when Codex rules cannot express it.
func Pattern(perm string) ([]string, bool) {
	inner, ok := strings.CutPrefix(perm, "Bash(")
	if !ok || !strings.HasSuffix(inner, ")") {
		return nil, false
	}
	inner = strings.TrimSuffix(strings.TrimSuffix(inner, ")"), ":*")
	fields := strings.Fields(inner)
	if len(fields) == 0 || strings.ContainsAny(inner, "*?") {
		return nil, false
	}
	return fields, true
}

// PrefixRule renders one Starlark prefix_rule line. decision is "allow" or "forbidden".
func PrefixRule(perm, decision string) (string, bool) {
	pat, ok := Pattern(perm)
	if !ok {
		return "", false
	}
	quoted := make([]string, len(pat))
	for i, p := range pat {
		quoted[i] = strconv.Quote(p)
	}
	rule := fmt.Sprintf("prefix_rule(pattern = [%s], decision = %q", strings.Join(quoted, ", "), decision)
	if decision == "forbidden" {
		rule += `, justification = "denied by harness.yaml"`
	}
	return rule + ")", true
}
