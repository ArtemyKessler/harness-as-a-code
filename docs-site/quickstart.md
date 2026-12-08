# Quickstart

This walks through putting an existing git repository under `hac` and running Claude Code in its sandbox. It assumes `hac` is [installed](install.md) and Docker is running.

!!! tip "Already have Claude Code or Codex configured?"
    Run [`hac import`](guides/import.md) instead of `hac init`: it drafts `harness.yaml` from your `.mcp.json`, `.claude/`, `.codex/` and personal settings.

## 1. Create the harness

```sh
cd my-project
hac init
```

`hac init` writes:

| File | Purpose |
|---|---|
| `harness.yaml` | the team layer: agents, instructions, network |
| `harness/rules/` | team instructions for the agents (Markdown) |
| `.claude/settings.json`, `.codex/hooks.json` | a guard hook that stops agents started on the host, outside the sandbox (override with `HAC_ALLOW_HOST=1`, which is logged) |
| `.gitignore` entries | `harness.local.yaml`, `.hac/`, `.devcontainer/hac/` |

It also prints a `CODEOWNERS` snippet: put the harness under review the same way you would infrastructure code.

The starter declaration:

```yaml title="harness.yaml"
version: 1
agents:
  claude-code: { version: "2.x" }
  codex:       { version: "0.x" }
instructions:
  - ./harness/rules/*.md
network:
  egress: [api.anthropic.com, api.openai.com]
```

Add a first rule for the agents:

```sh
cat > harness/rules/basics.md <<'EOF'
Run `npm test` before every commit. Never commit to main directly.
EOF
```

## 2. Lock and review

```sh
hac lock       # resolves agent versions, image digests, packages, skills → harness.lock
hac validate   # schema, policies, and that harness.lock matches the declaration
hac plan       # what the agent environment will be: permissions, network, MCP, context
```

Commit `harness.yaml`, `harness.lock` and `harness/` together. On the next change, `hac plan` shows the difference against the lock, which is what reviewers look at.

## 3. Start the sandbox

```sh
hac up
```

`hac up` builds the agent image (agents installed at the locked versions on top of `runtime.base`, by default a pinned `node:22` Debian image), the MCP servers and Envoy proxies, clones your repository into a Docker volume, and starts everything. Your working copy is never mounted into the sandbox.

## 4. Sign the agent in

By default each agent signs in with its subscription, once per login profile:

```sh
hac login claude-code     # prints a link; paste the code back
hac auth status
```

The login lives in a Docker volume shared by your projects and survives `hac down`. API keys and other methods: see [Agent sign-in](guides/agent-login.md).

## 5. Work with the agent

```sh
hac run claude-code       # or: hac run codex
```

The agent works in its own clone at `/workspace`, on the branch and commit your working copy had at `hac up`. It commits with your git identity; it cannot push. Each commit gets `Harness-Agent` and `Harness-Lock` trailers.

## 6. Bring the work back

When `hac run` exits, it fetches the agent's branches into `refs/remotes/agent/*` (you can also run `hac fetch` any time):

```sh
git log --oneline main..agent/main
git diff main agent/main
git merge --ff-only agent/main   # after review
git push
```

Your working copy, index and `HEAD` are never touched by `hac fetch`.

## 7. Stop

```sh
hac down             # stops containers; the agent's clone and caches stay
hac down --volumes   # also deletes volumes (refuses while the clone has unfetched work)
```

## Next steps

- Add [MCP servers](guides/mcp.md) and open the network they need.
- Give the project a [database or other services](guides/services.md).
- Learn what the sandbox does and does not protect against: [Security model](concepts/security.md).
