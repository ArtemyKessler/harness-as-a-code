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
// The HAC_ALLOW_HOST override is journaled as host.bypass in .hac/logs/host.jsonl (when .hac
// exists) with POSIX sh and printf only: hac need not be on the host PATH.
const guardCommand = `sh -c '[ -n "$HAC_SANDBOX" ] && exit 0; ` +
	`if [ -n "$HAC_ALLOW_HOST" ]; then d="${CLAUDE_PROJECT_DIR:-.}"; ` +
	`if [ -d "$d/.hac" ] && mkdir -p "$d/.hac/logs"; then u=$(printf %s "$USER" | tr -cd "A-Za-z0-9._-"); ` +
	`printf "{\"timeUnixNano\":\"%s000000000\",\"severityText\":\"WARN\",\"body\":\"agent session on the host (HAC_ALLOW_HOST)\",` +
	`\"attributes\":{\"hac.event\":\"host.bypass\",\"hac.source\":\"host\",\"hac.hook\":\"SessionStart\",\"hac.user\":\"%s\"},` +
	`\"resource\":{\"hac.local_hash\":\"none\",\"hac.lock_hash\":\"none\",\"hac.project\":\"\",\"service.name\":\"hac\"}}\n" ` +
	`"$(date +%s)" "$u" >> "$d/.hac/logs/host.jsonl"; fi; exit 0; fi; ` +
	`echo "{\"continue\":false,\"stopReason\":\"This repository runs agents only inside the hac sandbox: use hac run <agent> (emergency override: HAC_ALLOW_HOST=1)\"}"'`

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
