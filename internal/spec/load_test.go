package spec

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

const exampleYAML = `version: 1
agents:
  claude-code: { version: "2.x" }
  codex:       { version: "0.x" }
runtime:
  backend: compose
  base: ./harness/Dockerfile
instructions:
  - ./AGENTS.md
  - ./harness/rules/*.md
skills:
  - ./harness/skills/*
  - git+https://github.com/acme/team-skills@v1.4
mcp:
  github:
    image: ghcr.io/github/github-mcp-server@sha256:abc
    secrets: [GITHUB_TOKEN]
    network: [api.github.com]
  postgres:
    command: ./harness/tools/pg-mcp
    network: [db.internal:5432]
hooks:
  pre_tool:
    - match: Bash
      run: ./harness/hooks/block-dangerous.sh
permissions:
  allow: ["Bash(npm test)"]
  deny:  ["Bash(curl:*)"]
network:
  egress: [api.anthropic.com, api.openai.com]
  registries: [registry.npmjs.org]
model: { claude-code: claude-opus-5-5 }
volumes: [node_modules]
`

func repoFS(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for k, v := range files {
		m[k] = &fstest.MapFile{Data: []byte(v)}
	}
	return m
}

func baseFiles(yaml string) map[string]string {
	return map[string]string{
		"harness.yaml":                     yaml,
		"AGENTS.md":                        "# agents\n",
		"harness/rules/a.md":               "rule a\n",
		"harness/rules/b.md":               "rule b\n",
		"harness/skills/review/SKILL.md":   "skill\n",
		"harness/tools/pg-mcp":             "#!/bin/sh\n",
		"harness/hooks/block-dangerous.sh": "#!/bin/sh\n",
		"harness/Dockerfile":               "FROM x\n",
	}
}

func TestLoadExample(t *testing.T) {
	res, err := Load(repoFS(baseFiles(exampleYAML)), "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	h := res.Harness
	if len(h.MCP) != 2 {
		t.Fatalf("mcp = %d", len(h.MCP))
	}
	if got := *h.MCP["github"].Network; !reflect.DeepEqual(got, []string{"api.github.com"}) {
		t.Fatalf("network = %v", got)
	}
	wantInstr := []string{"AGENTS.md", "harness/rules/a.md", "harness/rules/b.md"}
	if !reflect.DeepEqual(res.Expanded.Instructions, wantInstr) {
		t.Fatalf("instructions = %v", res.Expanded.Instructions)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings = %v", res.Warnings)
	}
}

func TestLoadUnknownField(t *testing.T) {
	_, err := Load(repoFS(map[string]string{"harness.yaml": "version: 1\nfoo: 1\n"}), "harness.yaml")
	var le *LoadError
	if !errors.As(err, &le) || le.Line != 2 {
		t.Fatalf("err = %#v", err)
	}
}

func TestLoadRequiresVersion1(t *testing.T) {
	_, err := Load(repoFS(map[string]string{"harness.yaml": "version: 2\n"}), "harness.yaml")
	if err == nil || !strings.Contains(err.Error(), "unsupported version 2") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadMCPNeedsImageXorCommand(t *testing.T) {
	for name, body := range map[string]string{
		"both":    "mcp:\n  x: { image: a@sha256:1, command: ./harness/tools/pg-mcp, network: [] }\n",
		"neither": "mcp:\n  x: { network: [] }\n",
	} {
		files := baseFiles("version: 1\n" + body)
		_, err := Load(repoFS(files), "harness.yaml")
		if err == nil || !strings.Contains(err.Error(), "exactly one of image, command, package or url") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestLoadPathEscapes(t *testing.T) {
	cases := map[string]string{
		"instr-dotdot": "instructions: [../x.md]\n",
		"instr-abs":    "instructions: [/etc/passwd]\n",
		"instr-nested": "instructions: [harness/../../x]\n",
		"skills":       "skills: [../s]\n",
		"mcp-command":  "mcp:\n  x: { command: ../bin, network: [] }\n",
		"hook-run":     "hooks:\n  pre_tool: [{ match: Bash, run: /bin/evil }]\n",
	}
	for name, body := range cases {
		_, err := Load(repoFS(baseFiles("version: 1\n"+body)), "harness.yaml")
		if err == nil || !strings.Contains(err.Error(), "path escapes repository") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestLoadGlobNoMatchWarns(t *testing.T) {
	res, err := Load(repoFS(map[string]string{"harness.yaml": "version: 1\ninstructions: [harness/none/*.md]\n"}), "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "harness/none/*.md") {
		t.Fatalf("warnings = %v", res.Warnings)
	}
}

func TestLoadMissingExplicitFile(t *testing.T) {
	_, err := Load(repoFS(map[string]string{"harness.yaml": "version: 1\ninstructions: [./nope.md]\n"}), "harness.yaml")
	if err == nil || !strings.Contains(err.Error(), "nope.md") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadGitSkillNotExpanded(t *testing.T) {
	res, err := Load(repoFS(baseFiles(exampleYAML)), "harness.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"harness/skills/review", "git+https://github.com/acme/team-skills@v1.4"}
	if !reflect.DeepEqual(res.Expanded.Skills, want) {
		t.Fatalf("skills = %v", res.Expanded.Skills)
	}
}
