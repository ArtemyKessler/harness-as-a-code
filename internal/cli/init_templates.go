package cli

// initHarness is the minimal team declaration written by `hac init`.
const initHarness = `version: 1
agents:
  claude-code: { version: "2.x" }
  codex:       { version: "0.x" }
instructions:
  - ./harness/rules/*.md
network:
  egress: [api.anthropic.com, api.openai.com]
`

const codeownersHint = `Add to CODEOWNERS so harness changes need review:
  /harness.yaml       @your-team
  /harness.lock       @your-team
  /harness/           @your-team
  .claude/            @your-team
  .codex/             @your-team
  .agents/            @your-team
  AGENTS.md           @your-team
  CLAUDE.md           @your-team
  /.github/workflows/hac.yml @your-team
`
