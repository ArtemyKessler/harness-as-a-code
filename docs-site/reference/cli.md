# CLI reference

Every command takes `-C, --chdir <dir>` (repository root, default `.`). Exit codes: `0` success, `1` policy or layer violations, `2` usage or parse error. `hac <command> --help` prints the same information.

## Harness

| Command | What it does |
|---|---|
| `hac init` | Create a starter harness: `harness.yaml`, `harness/rules/`, host guard hooks, `.gitignore` entries; prints a `CODEOWNERS` snippet. |
| `hac import [--home <dir>] [--force] [--non-interactive] [--offline]` | Draft `harness.yaml` and `harness.local.yaml` from existing Claude Code and Codex configs. See [Import](../guides/import.md). |
| `hac validate` | Check the declaration, policies and that `harness.lock` matches. Offline. |
| `hac init --ci [--attest] [--force]` | Write the GitHub Actions workflow `.github/workflows/hac.yml`. See [CI](../guides/ci.md). |
| `hac lock [--upgrade] [--only runtime]` | Resolve and pin external artifacts into `harness.lock`. `--upgrade` re-resolves every pin to the newest allowed version; `--only runtime` re-pins only the base image. |
| `hac plan [--against <snapshot>] [--json]` | Show how the agent environment would change: permissions, network, MCP, context, personal items. |
| `hac render [--out <dir>]` | Render native agent configs and the plan snapshot (default `.hac/render`). |
| `hac version` | Print the `hac` version and the runtime image it uses. |

## CI

| Command | What it does |
|---|---|
| `hac ci check` | Everything a harness pull request must pass: `validate`, no committed personal layer, untouched guard hooks, the locked base image in the registry. |
| `hac ci plan --base <ref> [--format markdown\|json] [--out <file>]` | The environment diff against the merge base with `<ref>`, team layer only. |
| `hac ci comment --file <plan.md>` | Post or update the plan comment on the pull request and write the job summary. |
| `hac ci build-base [--push] [--platforms <list>]` | Build `runtime.base` from the git index and push it as `<runtime.image>:ctx-<hash>`; skips an existing image. |

## Sandbox

| Command | What it does |
|---|---|
| `hac up [--build] [--accept-changes] [--ssh-config]` | Build and start the sandbox. `--build` builds the `runtime.base` Dockerfile locally (required while CI builds of the base are not available); `--accept-changes` accepts harness path changes made since the last `hac up`; `--ssh-config` adds the `Include` line for hac's SSH hosts to `~/.ssh/config` without asking. |
| `hac run <agent> [-- args...]` | Start an agent in the sandbox, in the terminal; fetches its branches when it exits. |
| `hac shell` | Open a shell in the agent container. |
| `hac exec [--secrets NAME,...] [--yes] -- <command> [args...]` | Run a project command in the sandbox; the exit code is passed through. With `--secrets`, run in a one-shot exec container with real secrets from `exec.secrets`. See [Services](../guides/services.md#hac-exec-secrets). |
| `hac fetch` | Fetch the agent's branches into `refs/remotes/agent/*`; the working copy is not touched. |
| `hac drift` | Compare the running sandbox with the declaration, the lock and the last `hac up`. |
| `hac reset <service>` | Drop a sandbox service's data and start it again. |
| `hac down [--volumes] [--force]` | Stop the sandbox. `--volumes` also removes named volumes, the agent's clone included (refused while the clone holds unfetched work, unless `--force`). |

## Sign-in

| Command | What it does |
|---|---|
| `hac login <agent>` | Sign an agent in inside the sandbox (subscription). |
| `hac logout <agent> [--profile <name>]` | Sign out and delete the login volume. |
| `hac auth status [agent]` | Show how each agent signs in, until when, and which remote MCP servers wait for sign-in. |
| `hac mcp login <agent> <server>` | Sign an agent in to a remote OAuth MCP server. |

## Network

| Command | What it does |
|---|---|
| `hac egress suggest [--since <dur\|time>] [--write]` | Suggest egress entries from the hosts the proxy denied; `--write` adds them to the declaration. |

## Requests and journal

| Command | What it does |
|---|---|
| `hac requests [--all] [--json]` | List change requests filed by agents. |
| `hac requests show <id>` | Show a request with its file diff and plan. |
| `hac requests apply <id> [--yes] [--allow-sensitive]` | Apply a request: a branch for the team layer, `harness.local.yaml` for the personal one. |
| `hac requests reject <id> --reason <text>` | Reject a request; the agent sees the reason. |
| `hac logs [--event <name>]... [--session <id>] [--since <dur\|time>] [--json]` | Show the session journal. |

## Environment variables

| Variable | Effect |
|---|---|
| `HAC_ALLOW_HOST=1` | Let Claude Code or Codex start on the host in a `hac` project (logged). |
| `XDG_CACHE_HOME` | Where per-project sandbox state lives (`<XDG_CACHE_HOME>/hac/<project>`, default `~/.cache`). |
