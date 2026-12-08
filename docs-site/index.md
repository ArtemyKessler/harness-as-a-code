# Harness as Code

**`hac`** brings Infrastructure-as-Code ideas to agent harnesses. You declare the environment your coding agents work in (Claude Code and Codex: their versions, instructions, skills, MCP servers, hooks, permissions, network and secrets) in `harness.yaml`, pin every external artifact in `harness.lock`, and `hac` builds a hermetic sandbox from it that behaves the same on every machine of the team.

!!! warning "Status: MVP"
    `hac` is young. The format of `harness.yaml` may still change between minor versions, and a `harness.lock` is only accepted by a `hac` of the same minor version.

## Why

On a team, each developer's copy of the project slowly grows its own harness: locally written tools, differently configured MCP servers, personal settings, ad-hoc network access. Agents then behave differently on each machine, harness changes land without review, and nobody can say what an agent was actually allowed to do. `hac` treats the harness like infrastructure:

- **Declarative.** One reviewed declaration is the source of truth. The native configs of each agent are generated from it and never edited by hand.
- **Reproducible.** `hac lock` pins agent versions, image digests, MCP package trees and git skills. Everyone gets the same environment from the same commit.
- **Reviewable.** `hac plan` shows what a change does to permissions, network, MCP servers and the agent's context before it lands, the way `terraform plan` does.
- **Secure by default.** The agent always runs in a sandbox: network closed unless allowlisted, package registries read-only, secrets only for the MCP server that needs them, and its own clone of the repository instead of your working copy.
- **Changed by humans.** Inside the sandbox the harness is read-only. When an agent needs more access, it files a structured change request that a human applies or rejects.
- **Auditable.** Every session leaves an OpenTelemetry-compatible journal of tool calls, denials and requests, stamped with the hash of the lock it ran under.

## How it looks

```yaml title="harness.yaml"
version: 1
agents:
  claude-code: { version: "2.x" }
  codex:       { version: "0.x" }
instructions:
  - ./harness/rules/*.md
mcp:
  github:
    package: "npm:@modelcontextprotocol/server-github@2"
    secrets: [GITHUB_TOKEN]
    network: [api.github.com]
permissions:
  allow: ["Bash(npm test)"]
  deny:  ["Read(./.env*)"]
network:
  egress: [api.anthropic.com, api.openai.com]
  registries: [registry.npmjs.org]
```

```sh
hac lock              # pin versions and digests into harness.lock
hac plan              # review what the agent environment will be
hac up                # build and start the sandbox
hac run claude-code   # work with the agent inside it
hac fetch             # bring the agent's commits back for review
```

Next: [install hac](install.md) and follow the [quickstart](quickstart.md).
