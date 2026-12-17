# harness.yaml reference

`harness.yaml` is the team layer; `harness.local.yaml` is the personal layer, with the same format and the restrictions in the [Layer](#fields) column. Parsing is strict: unknown fields are errors. Paths are relative to the repository root.

## Example

```yaml
version: 1

agents:
  claude-code: { version: "2.x" }      # range; exact version in harness.lock
  codex:       { version: "0.x" }

runtime:
  base: ./harness/runtime/Dockerfile   # agent image base, built by CI
  image: ghcr.io/acme/app/hac-base     # where CI publishes it

instructions:
  - ./AGENTS.md
  - ./harness/rules/*.md

skills:
  - ./harness/skills/*
  - git+https://github.com/acme/team-skills@v1.4

mcp:
  github:
    package: "npm:@modelcontextprotocol/server-github@2"
    secrets: [GITHUB_TOKEN]
    network: [api.github.com]

hooks:
  pre_tool:
    - match: "Bash"
      run: ./harness/hooks/block-dangerous.sh

permissions:
  allow: ["Bash(npm test)", "Bash(npm run lint)"]
  deny:  ["Bash(curl:*)", "Read(./.env*)"]

network:
  egress: [api.anthropic.com, api.openai.com]
  registries: [registry.npmjs.org]     # GET/HEAD only

model: { claude-code: claude-opus-5-5 }
volumes: [node_modules]                # named volumes for speed

workspace:
  seed: [local.conf, .env.example: .env]
```

## Fields

| Field | Layer | Description |
|---|---|---|
| `version` | both | Format version, `1`. |
| `agents.<agent>.version` | team | `claude-code` and/or `codex`, with a version range. `hac lock` pins the exact version. |
| `runtime.base` | team | Dockerfile of the agent image base (e.g. `./harness/runtime/Dockerfile`). Its directory is the build context (not the repository root); the context hash and the CI-built digest are pinned in the lock. `hac up` pulls it by digest, `hac up --build` builds it locally. See [CI](../guides/ci.md). Without it, a pinned `node:22-bookworm-slim` is used. The base must be Debian or Ubuntu with node ≥ 20 and npm; if it already has `sshd`, `git`, `curl`, `bash` and `ca-certificates`, apt is not used. |
| `runtime.image` | team | Registry repository (no tag) CI publishes the base image to; required with `runtime.base`. |
| `runtime.attest` | team | `true`: verify GitHub artifact attestations of the base image (`ghcr.io` images; public repositories or GitHub Enterprise Cloud). |
| `runtime.backend` | team | `compose` (the only backend so far). |
| `instructions` | both | Markdown files or globs given to both agents as instructions. |
| `skills` | both | Skill directories (globs) or `git+https://…@<ref>` sources; git skills are pinned to a commit and content hash. |
| `mcp.<name>` | both | An MCP server; see [MCP servers](../guides/mcp.md) and the table below. |
| `hooks.pre_tool[]` | both | `match` (tool name pattern) and `run` (script under `harness/`). Scripts run from a read-only host copy. |
| `permissions.allow`, `.deny` | both | Agent permission rules, Claude Code syntax. The personal layer may only allow tools of its own MCP servers and cannot weaken `deny`. Rules that allow arbitrary execution are refused. |
| `network.egress` | team | Hosts (`example.com`, `*.example.com`) or `host:port` the agent may reach. A wildcard over a public suffix (`*.com`, `*.co.uk`, `*.github.io`) is refused. |
| `network.registries` | team | Package registries, reachable read-only (TLS interception, `GET`/`HEAD` only). |
| `model.<agent>` | both | Default model; a personal override is shown in `plan`. |
| `volumes` | team | Paths kept in named volumes (dependency directories, caches). |
| `autonomy` | personal | `auto` (default: no permission prompts inside the sandbox) or `prompt`. |
| `secrets.<NAME>` | personal | Source of a secret: `{env: VAR}`, `{file: path}` or `{keychain: {service, account}}`. |
| `workspace.seed` | team | Non-secret files outside git copied into the agent's clone once: `path` or `from: to`. Secret-looking names are refused. |
| `auth.<agent>` | personal | `method` (`subscription`, `setup_token`, `api_key`), `secret` (for key methods), `profile` (subscription). See [Agent sign-in](../guides/agent-login.md). |
| `auth_policy.<agent>` | team | `methods` allowed, `org` (Claude Code organization UUID), `workspace` (Codex workspace id). |
| `services.<name>` | team | Sandbox service: `image`, `env`, `ready`, `data`, `forward`. See [Services](../guides/services.md). |
| `generated` | team | Names of values `hac` generates (`[a-z0-9_]`), used as `${gen.<name>}`. |
| `app_env` | team | Environment of project code; templates with `${gen.<name>}`. |
| `agent_env` | team | Names of dev API keys given to the agent; values from personal `secrets`. |
| `exec.secrets`, `exec.network` | team | Secrets and extra egress available to `hac exec --secrets`. |

### `mcp.<name>`

| Field | Description |
|---|---|
| `image` | Container image; pinned by digest. |
| `command` | Stdio server script under `harness/tools/`. |
| `package` | `npm:<name>@<range>` or `pypi:<name><specifier>`; exact versions only in the personal layer. |
| `url` | Remote streamable HTTP server (https). |
| `auth` | For `url`: `none` (default), `header` or `oauth`. |
| `headers` | For `auth: header`; credential headers must use `${SECRET}`. |
| `args` | Arguments appended to the server command. |
| `env` | Literal, non-secret environment; `$` is refused. |
| `bin` | Package executable, when it differs from the package name. |
| `secrets` | Secret names delivered as files in `/run/hac/secrets`. |
| `network` | Hosts or `host:port` the server may reach; no network when absent. |
| `mounts` | `workspace:ro` (or `workspace` in the team layer) to give the server the agent's clone. |
