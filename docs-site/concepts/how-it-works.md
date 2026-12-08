# How it works

## Files

```text
harness.yaml         team layer: the declaration (in git, under CODEOWNERS)
harness.lock         pinned versions, digests and hashes of everything external (in git)
harness.local.yaml   personal layer (not in git)
harness/             rules, skills, hooks, tools, Dockerfile, package lock files (in git)
.hac/                generated: compose file, Envoy configs, Dockerfiles, native agent configs (not in git)
.devcontainer/hac/   generated devcontainer for IDEs (not in git)
```

Sandbox state that must not live in the repository (sandbox CA, SSH keys, secrets, generated passwords, the harness baseline) is kept in `$XDG_CACHE_HOME/hac/<project>/`.

## Pipeline

```text
harness.yaml ─┐
              ├─ merge ─ policy ─ render ─┬─ native configs (Claude Code managed settings, Codex /etc/codex)
harness.local ┘                           ├─ plan snapshot  ── hac plan diff
                                          └─ compose + Envoy ── hac up
harness.lock ── pins every external artifact used above
```

1. **Load and merge.** The personal layer may only add to the team layer (see below).
2. **Policy.** Violations make `validate`, `plan` and `up` fail with exit code 1 and a pointer to the offending field.
3. **Render.** `hac` renders the harness into the agents' *managed* configuration layers, which agents give priority over project and user settings. Inside the sandbox, project files like `.mcp.json` or `.claude/settings.json` therefore have no effect: everything comes from the declaration.
4. **Plan.** The rendered environment is snapshotted; `hac plan` diffs it against the lock and the running sandbox, including the agent's effective context (which instructions and skills, from where).

## Layers

| | Team layer `harness.yaml` | Personal layer `harness.local.yaml` |
|---|---|---|
| Lives in | git, reviewed | your machine only |
| Agents, runtime, network egress of the agent | yes | no |
| Instructions, skills | yes | adds its own |
| MCP servers | yes | adds its own (may declare their own egress; shown as a warning) |
| Permissions | allow and deny | `allow` only for its own MCP servers; cannot weaken `deny` |
| Secrets | declares names | gives each secret a source (env, file, keychain) |
| Model | team default | may override (visible in `plan` and the journal) |
| Sign-in | `auth_policy` restricts methods and organization | `auth` picks the method |
| Services, `app_env`, `agent_env`, `exec`, `workspace.seed` | yes | no |

Everything from the personal layer is marked `local:` in `plan`, in `up` output and in the session journal. Moving a personal item into the team is an ordinary pull request to `harness.yaml`.

## Lock

`harness.yaml` may use ranges and tags (`2.x`, `@v1.4`, `npm:pkg@^2`). `hac lock` resolves and pins:

- exact agent versions and the default model;
- digests of the base image, MCP images and service images;
- npm and PyPI MCP packages with their whole dependency tree (lock files under `harness/locks/mcp-<name>/`, their hashes in `harness.lock`);
- git skills as commit plus content hash;
- SHA-256 of local tools and hooks;
- the `hac` version: a `hac` of another minor version refuses the lock.

`hac validate` checks offline that the lock matches the declaration. `hac lock --upgrade` re-resolves every pin to the newest allowed version. Agent auto-update is disabled in the sandbox; upgrading an agent is a pull request with a new lock.

## Sandbox

The first backend is Docker Compose. `hac up` creates, per project:

- **agent** container: the base image plus the locked agents, the rendered configs and the `hac` runtime (hooks, wrappers). One agent at a time per sandbox.
- **mcp-&lt;name&gt;** container per MCP server, reached by the agents at `http://mcp-<name>:8080/mcp`. Stdio servers run behind `hac mcp-bridge`.
- **egress-&lt;service&gt;** Envoy proxy per container that has network access, and **tcp-&lt;service&gt;** relays for `host:port` destinations.
- **mcp-harness**: the built-in `harness` MCP server for change requests and the session journal.
- **service containers** you declare (databases and the like) and an **exec** container for `hac exec --secrets`.

Each container sits on internal networks with no route out. The only way out is its own Envoy, which allows exactly the declared hosts. See the [security model](security.md).

## The agent's clone

The agent never sees your working copy. `hac up` clones the repository into a Docker volume `<project>-workspace` (mounted at `/workspace`), at your current branch and commit. Your `.git` is mounted read-only as remote `host` (`/host-repo`); submodules and LFS objects come from the host's copies, without network. Shallow, partial and alternates repositories are refused.

Synchronization runs both ways:

- **Host → agent.** At session start and before every prompt, an agent hook runs `git fetch host` and fast-forwards the branch if the clone is clean and has not diverged; otherwise it tells the agent.
- **Agent → host.** `hac fetch` copies the agent's branches into `refs/remotes/agent/*` (for worktrees: `refs/remotes/agent-<dir>-<hash>/*`). Missing commits come as a git bundle with only what the host lacks, verified with `fsck` in a quarantine repository before they reach the host's objects. `hac run` does this after each session, `hac up` after start, `hac down` before stopping.

Files outside git are not copied, except non-secret files listed in `workspace.seed`. Secret files like `.env` never reach the agent; see [Services and app secrets](../guides/services.md) for how the code gets its configuration.

## Harness protection in the clone

A harness file in the clone (`harness.yaml`, `harness/`, `.claude/`, `.codex/`, `.mcp.json`, `CLAUDE.md`, `AGENTS.md`, and the files of git hook managers: `.husky/`, `.githooks/`, `.lefthook/`, `lefthook.yml`, `.pre-commit-config.yaml`, …) is accepted only if the same content exists in the history of the host's local branches or tags, not counting commits that came from the agent. Otherwise the agent wrapper refuses to start (also over SSH and from IDEs) and suggests reverting the file and filing a change request. To accept an agent's harness edit, merge its branch with `--no-ff` or commit the change yourself.

`hac fetch` warns about every agent branch whose new commits change such files, or files under the host's own `core.hooksPath` when it points into the working tree, and records them in the journal: the host's git runs hooks on commit, merge and checkout, so review those changes before you merge or check out the branch.

Hook scripts and command MCP servers run from a read-only copy of the host repository (`/etc/hac/repo`), never from the clone.

A new harness file appearing on the host is caught by `hac drift`: `hac run` refuses until you review it and run `hac up --accept-changes`. The baseline survives `hac down`.
