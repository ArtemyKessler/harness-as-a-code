# Import an existing project

```sh
hac import [--home <dir>] [--force] [--non-interactive] [--offline]
```

`hac import` drafts `harness.yaml` and `harness.local.yaml` from what is already configured for Claude Code and Codex, and writes a report, `hac-import-report.md`. It never changes or deletes the original files.

| From | To |
|---|---|
| `.mcp.json`, `.claude/settings.json`, `.codex/config.toml`, `.codex/hooks.json` | `harness.yaml` |
| `.claude/settings.local.json`, `~/.claude.json` (global servers and this project's), `~/.claude/settings.json`, `~/.codex/config.toml` | `harness.local.yaml` |
| `~/.claude/CLAUDE.md`, `~/.claude/skills/*`, `~/.codex/AGENTS.md`, `~/.agents/skills/*` | asked in the terminal: copied to `harness/local/` and referenced from the personal layer |
| `CLAUDE.md`, `AGENTS.md`, skills, commands and agents in the repository | stay where they are: agents read them themselves |
| `docker-compose.yml` / `compose.yaml`, `.env.example` | `services`, `app_env` drafts |

## What gets converted

- **MCP servers.** `npx`/`bunx`/`pnpm dlx` become `package: npm:…`, `uvx`/`pipx run` become `package: pypi:…`, `docker run` becomes `image`, a script from the repository becomes `command`, `url` becomes a remote server (`auth: header` when it has headers, `auth: oauth` for known OAuth servers). A package without a version gets one from the registry (`^<major>` for the team, exact for the personal layer; `--offline` skips the registry). One server found in several sources is merged: project beats Claude, Claude beats Codex.
- **Secrets.** `${VAR}` becomes a secret with source `{env: VAR}`. A value written literally in a config never reaches the drafts or the report: the personal layer gets a `keychain` placeholder and the report gives the command to store the value there. A personal server with a secret or OAuth is moved into the team draft (asked in a terminal), since a personal one would not pass `validate`.
- **Permissions and hooks.** `permissions.allow`/`deny` are carried over; `ask` goes to the report. `PreToolUse` hooks become scripts `harness/hooks/pre_tool-<n>.sh` (personal ones under `harness/local/hooks/`).
- **Model and registries.** `model` goes to the layer of its source. `network.registries` are guessed from repository files (`package-lock.json`, `go.mod`, `pyproject.toml`, `Cargo.toml`, …).
- **Workspace.** Untracked files are offered for `workspace.seed`; files that look like secrets are not.
- **Services.** From `docker-compose.yml`: `image`, environment (passwords become `${gen.*}`), `healthcheck` → `ready`, a named volume → `data`, a published port → `forward`. `build`, bind mounts, `privileged` and `ports` themselves go to the report. From `.env.example`: a URL pointing at a published localhost port becomes an `app_env` entry for the sandbox service with a generated password; other keys are suggested for `agent_env` or `exec.secrets`. `.env` itself is never read.

## The report

`hac-import-report.md` lists what was carried over, what was carried over with caveats and what was not; where to put secret values; `validate` violations in the drafts; which files no longer have an effect in the sandbox (delete them in the same pull request, keeping only the `hac` guard hook in `.claude/settings.json` and `.codex/hooks.json`); and the next steps: `hac lock`, `hac plan`, `hac up`, `hac mcp login`, `hac egress suggest`.

## When a harness already exists

If `harness.yaml` exists, import refuses; with `--force` it writes `harness.import.yaml` and `harness.local.import.yaml` next to it. A command MCP script outside `harness/` keeps its path and the report gives the `git mv` into `harness/tools/`; until then the draft does not pass `validate`.
