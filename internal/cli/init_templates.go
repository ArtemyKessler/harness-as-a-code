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

// guardCommand stops an agent session started outside the hac sandbox (spec Q15).
// Both Claude Code and Codex treat {"continue": false} from a SessionStart hook as "stop".
const guardCommand = `sh -c '[ -n "$HAC_SANDBOX" ] || [ -n "$HAC_ALLOW_HOST" ] || echo "{\"continue\":false,\"stopReason\":\"This repository runs agents only inside the hac sandbox: use hac run <agent> (emergency override: HAC_ALLOW_HOST=1)\"}"'`

const codeownersHint = `Add to CODEOWNERS so harness changes need review:
  /harness.yaml       @your-team
  /harness.lock       @your-team
  /harness/           @your-team
  .claude/            @your-team
  .codex/             @your-team
  .agents/            @your-team
  AGENTS.md           @your-team
  CLAUDE.md           @your-team
`
