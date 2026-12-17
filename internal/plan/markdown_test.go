package plan

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", "markdown", name)
	if *updateMD {
		os.WriteFile(p, got, 0o644)
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s differs:\n%s", name, got)
	}
}

var updateMD = flag.Bool("update-md", false, "rewrite markdown golden files")

var meta = ReportMeta{Base: "origin/main", BaseRev: "1111111111111111111111111111111111111111", LockBefore: "sha256:aaaa", LockAfter: "sha256:bbbb", HacVersion: "v0.2.0"}

func md(t *testing.T, cs []Change, m ReportMeta) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := FormatMarkdown(&b, cs, Snapshot{}, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestMarkdownAttentionFirst(t *testing.T) {
	cs := []Change{
		{Kind: "changed", Key: "context:AGENTS.md", Old: "100 tok", New: "120 tok"},
		{Kind: "added", Key: "egress:agent:api.example.com"},
		{Kind: "removed", Key: "deny:Bash(rm *)"},
		{Kind: "changed", Key: "pin:image:runtime", Old: "a", New: "b"},
		{Kind: "added", Key: "model:claude-code", New: "opus"},
	}
	out := md(t, cs, meta)
	if !strings.HasPrefix(string(out), Marker+"\n") {
		t.Fatal("marker not first")
	}
	a, o := bytes.Index(out, []byte("Needs attention")), bytes.Index(out, []byte("Other changes"))
	if a < 0 || o < a || bytes.Index(out, []byte("egress")) > o || bytes.LastIndex(out, []byte("AGENTS.md")) < o {
		t.Fatalf("order:\n%s", out)
	}
	golden(t, "attention.md", out)
}

func TestMarkdownNoChanges(t *testing.T) {
	golden(t, "nochanges.md", md(t, nil, meta))
}

func TestMarkdownBaseNote(t *testing.T) {
	m := meta
	m.BaseNote = "origin/main has no harness.yaml"
	out := md(t, []Change{{Kind: "added", Key: "agent:codex", New: "@openai/codex@0.9.1"}}, m)
	if !strings.Contains(string(out), "origin/main has no harness.yaml") {
		t.Fatalf("%s", out)
	}
}

func TestMarkdownEscapes(t *testing.T) {
	out := string(md(t, []Change{{Kind: "added", Key: "context:skills/a`b|<x>_*[y]"}}, meta))
	for _, raw := range []string{"a`b", "|<x>", "_*[y]"} {
		if strings.Contains(out, raw) {
			t.Fatalf("unescaped %q in:\n%s", raw, out)
		}
	}
	if !strings.Contains(out, "a\\`b\\|&lt;x&gt;\\_\\*\\[y\\]") {
		t.Fatalf("escaped form missing:\n%s", out)
	}
}

func TestMarkdownTruncates(t *testing.T) {
	var cs []Change
	for i := 0; i < 3000; i++ {
		cs = append(cs, Change{Kind: "added", Key: "context:" + strings.Repeat("x", 40) + itoa(i)})
	}
	m := meta
	m.Limit = MaxComment
	out := md(t, cs, m)
	if len(out) > MaxComment || !strings.Contains(string(out), "truncated, full report in the job artifact") {
		t.Fatalf("len %d", len(out))
	}
	if !strings.HasPrefix(string(out), Marker) {
		t.Fatal("marker lost")
	}
}

func TestMarkdownNoLimitKeepsEverything(t *testing.T) {
	var cs []Change
	for i := 0; i < 3000; i++ {
		cs = append(cs, Change{Kind: "added", Key: "context:" + strings.Repeat("x", 40) + itoa(i)})
	}
	out := string(md(t, cs, meta))
	if len(out) <= MaxComment || strings.Contains(out, "truncated") || !strings.Contains(out, itoa(2999)) {
		t.Fatalf("len %d", len(out))
	}
}
