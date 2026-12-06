package incontainer

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func patchInput(patch string) string {
	b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "apply_patch", "tool_input": map[string]string{"command": patch}})
	return string(b)
}

func fileInput(tool, p string) string {
	b, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": map[string]string{"file_path": p}})
	return string(b)
}

func TestProtectPaths(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{patchInput("*** Begin Patch\n*** Update File: harness.yaml\n@@\n-a\n+b\n*** End Patch\n"), 2},
		{patchInput("*** Begin Patch\n*** Add File: src/x.go\n+package x\n*** End Patch\n"), 0},
		{patchInput("*** Begin Patch\n*** Update File: src/a.go\n*** Move to: .codex/config.toml\n*** End Patch\n"), 2},
		{patchInput("*** Begin Patch\n*** Delete File: /workspace/AGENTS.md\n*** End Patch\n"), 2},
		{fileInput("Edit", "/workspace/sub/AGENTS.md"), 2},
		{fileInput("Write", "/tmp/x"), 0},
		{fileInput("Write", "/workspace/src/../harness.lock"), 2},
		{fileInput("Write", ".vscode/tasks.json"), 2},
		{fileInput("Write", "/workspace/.git/hooks/pre-push"), 2},
		{`{"tool_name":"Bash","tool_input":{"command":"ls"}}`, 0},
		{`not json`, 2},
		{`{"tool_name":"apply_patch","tool_input":{}}`, 2},
	}
	for _, c := range cases {
		var errb bytes.Buffer
		if got := ProtectPaths(strings.NewReader(c.in), &errb, nil); got != c.want {
			t.Errorf("%s: got %d (%s), want %d", c.in, got, errb.String(), c.want)
		}
		if c.want == 2 && !strings.HasPrefix(errb.String(), "hac: ") {
			t.Errorf("%s: reason %q", c.in, errb.String())
		}
	}
}

func TestProtectPathsReason(t *testing.T) {
	var errb bytes.Buffer
	ProtectPaths(strings.NewReader(fileInput("Edit", "/workspace/harness.yaml")), &errb, nil)
	if want := "hac: harness.yaml is part of the harness and read-only in the sandbox; ask for a harness change with the harness MCP tool request_change\n"; errb.String() != want {
		t.Fatalf("%q", errb.String())
	}
}

func TestProtectPathsHint(t *testing.T) {
	for _, in := range []string{
		`{"tool_name":"Write","tool_input":{"file_path":"/workspace/harness.yaml"}}`,
		`{"tool_name":"NotebookEdit","tool_input":{"notebook_path":"/workspace/harness/x.ipynb"}}`,
	} {
		var e strings.Builder
		if code := ProtectPaths(strings.NewReader(in), &e, nil); code != 2 ||
			!strings.HasSuffix(strings.TrimSpace(e.String()), "; ask for a harness change with the harness MCP tool request_change") {
			t.Fatalf("%s: code %d: %s", in, code, e.String())
		}
	}
}
