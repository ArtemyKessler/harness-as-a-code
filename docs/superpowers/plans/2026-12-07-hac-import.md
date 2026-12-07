# hac import Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `hac import` turns an existing project's Claude Code and Codex configuration (project and user level) into draft `harness.yaml` / `harness.local.yaml` that pass `hac validate`, plus a report of everything it could not carry over.

**Architecture:** A new package `internal/importer` does all the work as pure functions over an `fs.FS` view of the repository and of the user's home, a `Registry` for package metadata and an `Asker` for the interactive choices. It reads sources into one raw model (`Server`, `Settings`), translates and merges them into a `Draft` (team and personal layers with a source comment per item), and builds a `Report`. `internal/cli/import.go` wires the command: real file systems, `git ls-files`, the terminal, writing files, and validating the drafts with `policy.Resolve` before printing the summary.

**Tech Stack:** Go 1.24 (`GOTOOLCHAIN=local`), `gopkg.in/yaml.v3` (nodes with comments), `github.com/pelletier/go-toml/v2` (already a dependency), `net/http` for registry metadata. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-07-hac-import-design.md` §5 (import), with §4 (the MCP model, merged in PR #7) as the target format.

## Global Constraints

- Go stays 1.24: every command runs with `GOTOOLCHAIN=local`. No new modules.
- Import never changes or deletes source files (§5.5). It writes only `harness.yaml`, `harness.local.yaml`, `harness/hooks/*`, `harness/local/*`, `hac-import-report.md` and appends to `.gitignore`.
- A secret value read from any source is never written to any output file, the report or the terminal (§5.2). Only secret names and source stubs are written.
- Network is used only for registry metadata: `https://registry.npmjs.org/<name>` (`dist-tags.latest`) and `https://pypi.org/pypi/<name>/json` (`info.version`) (§5). `--offline` makes no requests.
- The drafts must pass `validate` (`policy.Resolve` with no violations; `lock.absent` is expected until `hac lock`) whenever the sources allow it; every violation that remains is listed in the report (§5.5).
- Refuse when `harness.yaml` exists; with `--force` write `harness.import.yaml` and `harness.local.import.yaml` instead (§5.5).
- Each draft item carries a source comment: `# from <file>: <key>` (§5.5), with `~` for the home directory (`# from ~/.claude.json (personal): github`).
- Report file name: `hac-import-report.md` in the repository root, added to `.gitignore` (§5.5).
- User-facing text (report, summary, prompts) in Russian, like the rest of hac's docs; code identifiers and test names in English.

## Decisions this plan adds (the spec leaves them to the builder)

- **Command MCPs outside `harness/`:** the draft keeps the original path and the report gives the `git mv` to `harness/tools/` (import does not move files). Until the move the draft fails `policy.unprotected-source`; the report says so in its validation section. This is the one known case where the draft cannot pass `validate` by itself.
- **A secret-looking literal in `args`:** the argument is dropped from the draft and the report names the server and the position, with the advice to pass it through `env` and a secret. Args have no `${}` placeholders in the MCP model.
- **User instructions and skills** (`~/.claude/CLAUDE.md`, `~/.claude/skills/*`, `~/.codex/AGENTS.md`, `~/.agents/skills/*`): copied to `harness/local/` only when the person says yes in the terminal. Without a terminal they are listed in the report only, because they are personal content.
- **Host guard:** the inert `.claude/settings.json` / `.codex/hooks.json` are not deleted by import. The report advises replacing them with the host guard and shows the `hac init` hook (the `guardCommand` JSON). An existing hac guard hook in a source is recognised and skipped silently, not reported as an unsupported `SessionStart` hook.
- **MCP names hac rejects** (`spec.MCPServiceName` error, or `harness`): the server is renamed to a valid name (lowercase, `[a-z0-9-]`, `harness` → `harness-mcp`), and the report records the rename.
- **Windows wrappers:** `cmd /c <cmd> …` and `cmd.exe /c …` are unwrapped before translation.

## Review Focus

1. **A secret literal anywhere in a source** (env value, header value, `args`, `bearer_token`, URL userinfo): no output file, report line or summary line contains the value. Test in Task 2 and an end-to-end check in Task 8.
2. **A malformed or unreadable source** (broken JSON in `~/.claude.json`, invalid TOML): import continues with the other sources and the report names the file and the parse error. Test in Task 1.
3. **`~/.claude.json` with many projects:** only `mcpServers` at the top and `projects["<this repo>"]` are read, matching the repository path after `filepath.Clean` and `EvalSymlinks`, and with or without a trailing slash; servers of other projects never appear. Test in Task 1.
4. **Server names hac rejects** (`My Server`, `harness`, `a_b`): renamed to valid names without collisions, with the rename in the report. Test in Task 3.
5. **`npx` invocations in their real shapes:** `npx -y pkg`, `npx --yes pkg@1.2.3 --flag`, `npx -p pkg bin`, `npx --package=pkg bin`, `cmd /c npx -y pkg`, scoped `@scope/pkg@^2`. Each gives the right `package`, `bin` and `args`. Test in Task 2.

---

### Task 1: Source readers

**Files:**
- Create: `internal/importer/source.go`, `internal/importer/source_test.go`, `internal/importer/testdata/` (fixtures: `repo/.mcp.json`, `repo/.claude/settings.json`, `repo/.claude/settings.local.json`, `repo/.codex/config.toml`, `repo/.codex/hooks.json`, `home/.claude.json`, `home/.claude/settings.json`, `home/.codex/config.toml`, `home/.claude/CLAUDE.md`, `home/.claude/skills/review/SKILL.md`)

**Interfaces:**
- Produces:
  - `type Layer int` with `Team`, `Personal`.
  - `type Origin struct { File string; Key string; Layer Layer }`. `File` is repo-relative (`.mcp.json`) or `~/…` for home files.
  - `type Server struct { Name string; Origin Origin; Command string; Args []string; Env map[string]string; Type string /* stdio|http|sse */; URL string; Headers map[string]string; BearerEnv string; EnvHeaders map[string]string /* header → env var */ }`
  - `type HookCmd struct { Event, Matcher, Command string; Origin Origin }`
  - `type Settings struct { Allow, Deny, Ask []string; Hooks []HookCmd; Model map[string]string /* agent → model */; Env map[string]string; Other []Note /* approval_policy, sandbox_mode, .codex/rules… */; Origin map[string]Origin }`
  - `type Note struct { Origin Origin; Text string }`
  - `type Sources struct { Servers []Server; Team, Personal Settings; Instructions []PersonalFile; Problems []Note }`
  - `type PersonalFile struct { Path string /* ~/… */; Kind string /* instructions|skill */; Agent string }`
  - `func Read(repo, home fs.FS, repoPath string) Sources`. `repoPath` is the absolute repository path, used to find `projects[...]` in `~/.claude.json`.

- [ ] **Step 1: Write the failing tests** in `source_test.go` with `fstest.MapFS` built from `testdata/`:
  - `TestReadClaudeProjectMCP`: `.mcp.json` `{"mcpServers":{"github":{"command":"npx","args":["-y","@modelcontextprotocol/server-github"],"env":{"GITHUB_PERSONAL_ACCESS_TOKEN":"${GITHUB_TOKEN}"}}}}` → one `Server{Name:"github", Origin:{File:".mcp.json", Key:"github", Layer:Team}, Command:"npx", Args:[-y …], Env:{…}}`.
  - `TestReadClaudeUserProjects`: `~/.claude.json` with top-level `mcpServers.linear` (`type: http`, url) and `projects` holding `"/work/app"`, `"/work/app/"` (should not double-count: only one exact match after cleaning), and `"/work/other"`. `repoPath="/work/app"` → `linear` and the `/work/app` server, both `Layer: Personal`, `File: "~/.claude.json"`. No server of `/work/other`.
  - `TestReadCodexConfig`: `[mcp_servers.docs] url = "https://mcp.example.com/mcp"`, `bearer_token_env_var = "DOCS_TOKEN"`, `[mcp_servers.fs] command = "uvx"`, `args = ["mcp-server-fs"]`, `env_http_headers = {"X-Key" = "X_KEY"}` on a url server; `model = "gpt-5.5"`; `approval_policy = "never"` → servers with `BearerEnv`, `EnvHeaders`, `Settings.Model["codex"] == "gpt-5.5"`, one `Other` note naming `approval_policy`.
  - `TestReadClaudeSettings`: `.claude/settings.json` with `permissions.allow`, `deny`, `ask`, `model`, `env`, `hooks.PreToolUse` (`matcher: "Bash"`, command `./scripts/check.sh`), `hooks.SessionStart` with the hac guard command (`guardCommand` from `internal/cli`) and one other `PostToolUse` hook → `Team.Allow/Deny/Ask`, `Model["claude-code"]`, `Env`, one `HookCmd{Event:"PreToolUse"}`, one `Other` note for `PostToolUse`, and nothing for the guard. `settings.local.json` lands in `Personal`.
  - `TestReadMalformedSource`: `~/.claude.json` = `{"mcpServers": {` → `Problems` has one note naming `~/.claude.json`, and `.mcp.json` servers are still read.
  - `TestReadPersonalFiles`: `~/.claude/CLAUDE.md` and `~/.claude/skills/review/` → two `PersonalFile`s (`instructions`/`claude-code`, `skill`/`claude-code`).

- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/importer/ -run TestRead` — Expected: FAIL (package does not exist).

- [ ] **Step 3: Implement `Read`** in `source.go`. JSON with `encoding/json` into small private structs. TOML with `go-toml/v2` into a private struct (`mcp_servers` map, `model`, `approval_policy`, `sandbox_mode`). Each file is read independently; a read or parse error becomes a `Problems` note and the file is skipped. To recognise the guard, compare the command with the hac guard: move `guardCommand` from `internal/cli/init_templates.go` to `internal/render/guard.go` as `render.GuardCommand` (and keep `cli` using it), so `importer` does not import `cli`. `.codex/rules` present → one `Other` note. Servers keep the order of their source files: `.mcp.json`, `.claude/settings.json`, `.codex/config.toml`, `.claude/settings.local.json`, `~/.claude.json`, `~/.claude/settings.json`, `~/.codex/config.toml` (§5.1 table order).

- [ ] **Step 4: Run** the same command — Expected: PASS. Then `GOTOOLCHAIN=local go test ./...` — Expected: all ok.

- [ ] **Step 5: Commit** `feat(import): read Claude Code and Codex configuration sources`.

### Task 2: Translate one server

**Files:**
- Create: `internal/importer/translate.go`, `internal/importer/translate_test.go`
- Modify: `internal/policy/mcp.go`, `internal/policy/secrets.go` (export the heuristics)

**Interfaces:**
- Consumes: `Server`, `Origin` (Task 1); `mcpcatalog.ForPackage`, `mcpcatalog.ForURL`.
- Produces:
  - In `policy`: `func SecretLiteral(value string) bool` (the existing `secretPatterns`) and `func SecretEnvName(name string) bool` (the existing `secretEnv`). Existing callers use them.
  - `type SecretRef struct { Name string; Source spec.SecretSource; Literal bool /* value was a literal: keychain stub, report tells where to put it */ ; Origin Origin }`
  - `type Translated struct { Name string; MCP spec.MCP; Secrets []SecretRef; Origin Origin; Caveats []string; Skipped string /* non-empty: not transferable, the reason */; MergeKey string /* "npm:<name>", "pypi:<name>", "url:<url>", else "name:<name>" */; WantVersion bool /* package with no version: Task 5 fills it */ }`
  - `func Translate(s Server) Translated`

- [ ] **Step 1: Write the failing tests** (table-driven `TestTranslate`, one row per case; assert `MCP`, `Secrets`, `Caveats` count, `Skipped`):
  - `npx -y @modelcontextprotocol/server-github` → `Package: "npm:@modelcontextprotocol/server-github"` with no range, `WantVersion: true`, `Network` from the catalog (`api.github.com`).
  - `npx --yes pkg@1.2.3 --flag x` → `npm:pkg@1.2.3`, `Args: [--flag x]`.
  - `npx -p pkg tool a` and `npx --package=pkg tool a` → `npm:pkg`, `Bin: "tool"`, `Args: [a]`.
  - `cmd /c npx -y @scope/pkg@^2` → `npm:@scope/pkg@^2`.
  - `bunx pkg`, `pnpm dlx pkg` → npm.
  - `uvx mcp-server-fetch --x` and `pipx run mcp-server-fetch` → `pypi:mcp-server-fetch`, args; `uvx pkg==1.0` → `pypi:pkg==1.0`.
  - `docker run -i --rm -e GITHUB_TOKEN -e MODE=ro ghcr.io/x/y@sha256:… --stdio` → `Image`, `Args: [--stdio]`, `Env: {MODE: ro}`, secret `GITHUB_TOKEN` (source `{env: GITHUB_TOKEN}`); `--rm`/`-i` silently dropped, any other flag (`-v /x:/y`) → a caveat.
  - `./scripts/mcp.sh a` → `Command: "./scripts/mcp.sh"`, `Args: [a]`, caveat "перенесите в harness/tools/"; `./harness/tools/x` → no caveat.
  - `node /home/u/server.js` and `/usr/local/bin/foo` → `Skipped` non-empty.
  - `Type: http`, url, no headers, catalog says OAuth (`https://mcp.linear.app/mcp`) → `Auth: oauth`; unknown host, no headers → `Auth: ""` (none); headers `{Authorization: "Bearer ${TOKEN}"}` → `Auth: header`, header kept, secret `TOKEN` `{env: TOKEN}`.
  - Codex `BearerEnv: "DOCS_TOKEN"` → `Auth: header`, `Headers: {Authorization: "Bearer ${DOCS_TOKEN}"}`, secret `DOCS_TOKEN`. `EnvHeaders: {X-Key: X_KEY}` → `Headers: {X-Key: "${X_KEY}"}`.
  - env `{GITHUB_PERSONAL_ACCESS_TOKEN: "${GITHUB_TOKEN}"}` → secret named `GITHUB_PERSONAL_ACCESS_TOKEN` with source `{env: GITHUB_TOKEN}`, not in `Env`. `${VAR:-default}` is handled like `${VAR}`.
  - env `{API_KEY: "abc123"}` (secret name) and `{FOO: "ghp_<36 chars>"}` (secret value) → `Literal: true` secrets with source `{keychain: {service: "hac", account: "<NAME>"}}`; `{MODE: "ro"}` → `Env`.
  - **Review Focus 1:** header `Authorization: "Bearer ghp_<36>"`, arg `--token ghp_<36>`, URL `https://u:p@h/mcp`: the translated value, marshalled with `yaml.Marshal(t)`, contains none of the literals; the arg is dropped and a caveat names its position; URL userinfo is stripped with a caveat.
  - Every `Network` is non-nil: catalog hosts, the `url` host is not repeated there, unknown → `&[]string{}` plus caveat "запустите сессию и `hac egress suggest`".

- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/importer/ -run TestTranslate` — Expected: FAIL.

- [ ] **Step 3: Implement `Translate`** and export the two policy helpers (keep policy tests green). Secret names are made env-safe (`[A-Z0-9_]`, upper case). The `cmd /c` unwrap and the runner table (`npx`, `bunx`, `pnpm dlx`, `uvx`, `pipx run`, `docker run`) live in one function `runner(cmd string, args []string) (eco, pkg, bin string, rest []string, ok bool)`.

- [ ] **Step 4: Run** the test, then `GOTOOLCHAIN=local go test ./...` — Expected: PASS / all ok.

- [ ] **Step 5: Commit** `feat(import): translate MCP servers into the harness model`.

### Task 3: Merge servers and place them in layers

**Files:**
- Create: `internal/importer/merge.go`, `internal/importer/merge_test.go`, `internal/importer/ask.go`

**Interfaces:**
- Consumes: `Translated` (Task 2).
- Produces:
  - `type Asker interface { Choose(question string, options []string, def int) int }` and `type Defaults struct{}` (always returns `def`).
  - `type Placed struct { Translated; Layer Layer; Comment string /* "from .mcp.json: github" or "from ~/.claude.json (personal): github" */ ; Moved bool /* personal source placed in team */ }`
  - `type Merged struct { Servers []Placed; Notes []Note /* conflicts, renames, skips */ }`
  - `func Merge(ts []Translated, ask Asker) Merged`

- [ ] **Step 1: Write the failing tests:**
  - `TestMergeSameKey`: GitHub in `.mcp.json` (args `[--toolsets repos]`) and in `~/.codex/config.toml` (no args) → one server, project version wins, one note naming both sources and the differing `args`.
  - `TestMergeSameNameDifferentServer`: `docs` in `.mcp.json` (npm a) and `docs` in `~/.claude.json` (npm b) → `.mcp.json` wins, the other in `Notes` as not imported.
  - `TestMergePriority`: same key in `~/.claude.json` and `~/.codex/config.toml` → Claude wins.
  - `TestMergePersonalWithSecretMovesToTeam`: a personal server with a secret, with `Defaults` → `Layer: Team`, `Moved: true`, comment `from ~/.claude.json (personal): x`. With an asker answering "пропустить" → not placed, note added. Same for `Auth: oauth`.
  - `TestMergePersonalUnpinned`: a personal package without an exact version stays `Layer: Personal` with `WantVersion: true` (Task 5 pins it exactly).
  - `TestMergeRenamesInvalid` (**Review Focus 4**): names `My Server`, `harness`, `a_b`, and `my-server` already taken → `my-server-2`, `harness-mcp`, `a-b`; each rename in `Notes`; every result passes `spec.MCPServiceName`.
  - `Skipped` servers go to `Notes` only.

- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/importer/ -run TestMerge` — Expected: FAIL.

- [ ] **Step 3: Implement `Merge`.** Key = `MergeKey`, falling back to name; priority project > Claude user > Codex user (by `Origin.File`). Ask text: «Сервер <имя> из <файл> требует секрет (или OAuth). В личном слое это не пройдёт validate. Перенести в командный черновик?» with options `["в команду", "пропустить"]`, default 0.

- [ ] **Step 4: Run** the test, then the full suite — Expected: PASS / all ok.

- [ ] **Step 5: Commit** `feat(import): merge servers across sources and place them in layers`.

### Task 4: Other settings

**Files:**
- Create: `internal/importer/settings.go`, `internal/importer/settings_test.go`

**Interfaces:**
- Consumes: `Settings`, `HookCmd` (Task 1); `Placed` (Task 3, to know personal MCP names for `local.allow`).
- Produces:
  - `type HookFile struct { Path string /* harness/hooks/pre_tool-<n>.sh */; Body []byte; Rule spec.HookRule; Layer Layer; Comment string }`
  - `type SettingsDraft struct { Team, Personal spec.Permissions; Hooks []HookFile; Model map[Layer]map[string]string; Registries []string; Agents map[string]spec.Agent; Notes []Note; Comments map[string]string /* draft path → comment */ }`
  - `func ConvertSettings(src Sources, servers []Placed, repo fs.FS, versions AgentVersions) SettingsDraft`
  - `type AgentVersions map[string]string /* agent → "2.x", "" = unknown */`

- [ ] **Step 1: Write the failing tests:**
  - `TestSettingsPermissions`: team allow/deny copied; `ask` → note; an allow matching `policy.wildcard-exec` (`Bash(*)`) → kept and a note (the report's validation section shows it again). Personal allows of a personal MCP (`mcp__mine__*`) kept in `Personal`; other personal allows → note only (`local.allow`).
  - `TestSettingsHooks`: PreToolUse `matcher: Bash`, command `./scripts/check.sh --x` → `harness/hooks/pre_tool-1.sh` with body `#!/bin/sh\n./scripts/check.sh --x\n` and rule `{Match: "Bash", Run: "./harness/hooks/pre_tool-1.sh"}`; personal hooks go to `Personal`; numbering is per file without gaps.
  - `TestSettingsModel`: Claude and Codex models land in the layer of their source.
  - `TestSettingsEnv`: settings `env` → note with mark «5c», values never in the note (keys only).
  - `TestSettingsRegistries`: repo FS with `package-lock.json`, `go.mod`, `pyproject.toml`, `Cargo.toml` → `[registry.npmjs.org, proxy.golang.org, pypi.org, files.pythonhosted.org, index.crates.io, static.crates.io]` (sorted, deduplicated). `pnpm-lock.yaml`, `yarn.lock`, `requirements-dev.txt` also count. Only the repository root and one directory level are scanned.
  - `TestSettingsAgents`: `AgentVersions{"claude-code": "2.x", "codex": ""}` → claude `2.x`, codex taken as unknown → note «версия не проверена».

- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/importer/ -run TestSettings` — Expected: FAIL.

- [ ] **Step 3: Implement `ConvertSettings`.**

- [ ] **Step 4: Run** the test, then the full suite — Expected: PASS / all ok.

- [ ] **Step 5: Commit** `feat(import): permissions, hooks, model, registries and agents`.

### Task 5: Versions from registries and host CLIs

**Files:**
- Create: `internal/importer/registry.go`, `internal/importer/registry_test.go`

**Interfaces:**
- Produces:
  - `type Registry interface { Latest(eco, name string) (string, error) }`
  - `func HTTPRegistry(client *http.Client, npmBase, pypiBase string) Registry` (defaults `https://registry.npmjs.org`, `https://pypi.org/pypi`). npm: `GET <npmBase>/<name>` with `/` in scoped names escaped as `%2f` → `dist-tags.latest`; PyPI: `GET <pypiBase>/<name>/json` → `info.version`.
  - `type Offline struct{}` (always error `offline`).
  - `func PinVersions(servers []Placed, reg Registry) (out []Placed, notes []Note)`: team package without version → `@^<major>` (npm) / `>=<major>` (pypi, as `>=X,<X+1`) of the latest version; personal package without exact version → exact latest (`@X.Y.Z` / `==X.Y.Z`). On error: team → `@*` / no specifier with note «уточнит hac lock»; personal → server removed with note.
  - `func HostAgentVersions(run func(name string, args ...string) ([]byte, error), reg Registry) (AgentVersions, []Note)`: `claude --version`, `codex --version` → `<major>.x`; no CLI → latest from npm (`@anthropic-ai/claude-code`, `@openai/codex`) as `<major>.x` with a note; both fail → `""`.

- [ ] **Step 1: Write the failing tests** with `httptest.Server`: `TestHTTPRegistryNpmScoped` (request path `/@scope%2fpkg`, answer `{"dist-tags":{"latest":"2.4.1"}}` → `2.4.1`), `TestHTTPRegistryPyPI`, `TestPinVersionsTeamRange` (`npm:x` → `npm:x@^2`, `pypi:y` latest `2025.1.3` → `pypi:y>=2025,<2026`), `TestPinVersionsPersonalExact`, `TestPinVersionsOffline` (team `npm:x@*`, personal removed, two notes), `TestHostAgentVersions` (fake run returning `2.1.337 (Claude Code)` and `codex-cli 0.174.0` → `2.x`, `0.x`; run error for codex + registry `0.180.0` → `0.x` plus note).

- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/importer/ -run 'TestHTTPRegistry|TestPinVersions|TestHostAgentVersions'` — Expected: FAIL.

- [ ] **Step 3: Implement.** The `Package` string is rebuilt with `spec.ParsePackage` + the new spec, and the result must parse again with `spec.ParsePackage` (assert in tests).

- [ ] **Step 4: Run** the tests, then the full suite — Expected: PASS / all ok.

- [ ] **Step 5: Commit** `feat(import): package and agent versions from registries`.

### Task 6: Draft writer

**Files:**
- Create: `internal/importer/draft.go`, `internal/importer/draft_test.go`, `internal/importer/testdata/golden/harness.yaml`, `internal/importer/testdata/golden/harness.local.yaml`

**Interfaces:**
- Consumes: `Placed` (Tasks 3, 5), `SettingsDraft` (Task 4), `SecretRef` (Task 2).
- Produces:
  - `type Draft struct { Team, Local []byte; Files map[string][]byte /* harness/hooks/*, harness/local/* */ }`
  - `type Inputs struct { Servers []Placed; Settings SettingsDraft; Seed []string; Personal []PersonalFile; Copy map[string][]byte /* PersonalFile.Path → content, chosen in Task 9 */ }`
  - `func Build(in Inputs) (Draft, error)`

- [ ] **Step 1: Write the failing tests:**
  - `TestBuildGolden`: inputs from the Task 1 fixtures run through Tasks 2–5 with a fake registry → `Team`/`Local` equal the golden files (update with `-update`). The golden shows: `version: 1`, `agents`, `runtime` from `hac init` defaults (no `runtime` key: defaults), `network.egress: [api.anthropic.com, api.openai.com]` from `initHarness` plus `network.registries`, `mcp` entries each with a head comment `# from …`, `permissions`, `hooks.pre_tool`, `model`, `workspace.seed`; in `Local`: `secrets` sources (`{env: GITHUB_TOKEN}`, `{keychain: {service: hac, account: API_KEY}}`), personal MCPs, personal permissions, `instructions`/`skills` for copied personal files.
  - `TestBuildParses`: `spec.Load` accepts both outputs, and `policy.Resolve` on a `fstest.MapFS` with `Team`, `Local` and `Files` (plus an empty `./harness/tools/x` for command servers under `harness/`) returns no violations.
  - `TestBuildNoSecretValues` (**Review Focus 1**): with the secret literals of Task 2's fixture, no byte slice in `Draft` contains any of them.
  - `TestBuildPersonalCopy`: `Copy{"~/.claude/CLAUDE.md": …}` → `Files["harness/local/claude-code/CLAUDE.md"]` and `instructions: [./harness/local/claude-code/CLAUDE.md]` in `Local`; a skill directory → `harness/local/claude-code/skills/<name>/…` and `skills: [./harness/local/claude-code/skills/<name>]`.

- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/importer/ -run TestBuild` — Expected: FAIL.

- [ ] **Step 3: Implement `Build`** with `yaml.Node` trees (map keys in a fixed order: `version, agents, network, mcp, permissions, hooks, model, workspace, secrets, instructions, skills`; MCP names sorted). Comments go in `HeadComment` of the key node. Flow style for short lists (`[a, b]`), block for maps of MCPs. Output starts with `# черновик hac import: проверьте и закоммитьте` (team) / `# личный слой (не коммитится)` (local).

- [ ] **Step 4: Run** the tests, then the full suite — Expected: PASS / all ok.

- [ ] **Step 5: Commit** `feat(import): write commented harness drafts`.

### Task 7: Untracked files

**Files:**
- Create: `internal/importer/untracked.go`, `internal/importer/untracked_test.go`

**Interfaces:**
- Produces:
  - `type FileChoice struct { Path string; Secret bool }`
  - `func Untracked(paths []string, volumes []string) []FileChoice`: drops dependency and cache directories (`node_modules`, `.venv`, `venv`, `target`, `dist`, `build`, `.next`, `__pycache__`, `.pytest_cache`, `.gradle`, `.cache`, `.hac`, `.devcontainer/hac`, plus `volumes`), drops `harness.local.yaml`, `hac-import-report.md` and anything under `harness/local/`; marks secret-looking names with the same rule as `policy.seed-secret` (export it from `policy` as `SecretFileName(path string) bool`).
  - `func ChooseSeed(files []FileChoice, ask Asker, interactive bool) (seed []string, notes []Note)`: secret files are never offered and become notes with «5c»; non-secret files are offered one by one (`["в workspace.seed", "пропустить"]`, default «пропустить») only when `interactive`; otherwise each becomes a note.

- [ ] **Step 1: Write the failing tests:** `TestUntrackedFilters` (input `node_modules/a`, `.venv/x`, `local.conf`, `.env`, `.env.example`, `certs/dev.pem`, `notes/todo.md`, `harness/local/x` → `local.conf`, `.env`(secret), `.env.example`, `certs/dev.pem`(secret), `notes/todo.md`), `TestChooseSeedInteractive` (asker says yes to `local.conf` → seed `[local.conf]`, `.env` only a note), `TestChooseSeedNonInteractive` (no seed, every file a note).

- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/importer/ -run 'TestUntracked|TestChooseSeed'` — Expected: FAIL.

- [ ] **Step 3: Implement.**

- [ ] **Step 4: Run** the tests, then the full suite — Expected: PASS / all ok.

- [ ] **Step 5: Commit** `feat(import): triage untracked files into workspace.seed`.

### Task 8: Report

**Files:**
- Create: `internal/importer/report.go`, `internal/importer/report_test.go`

**Interfaces:**
- Consumes: every `Note`, `Placed`, `SecretRef`, the violations from `policy.Resolve`.
- Produces:
  - `type Report struct { Moved, Caveats, NotMoved []string; Secrets []SecretRef; Violations []spec.Violation; Inert []string; NextSteps []string }`
  - `func (r Report) Markdown() []byte` and `func (r Report) Summary() string` (counts per section plus the next steps, at most 15 lines).

- [ ] **Step 1: Write the failing tests:**
  - `TestReportSections`: the Markdown has the headings `## Перенесено`, `## Перенесено с оговорками`, `## Не перенесено`, `## Секреты: куда положить значения`, `## Проверка черновиков`, `## Файлы, которые в песочнице больше не действуют`, `## Дальше`, in this order; an empty section prints «нет».
  - `TestReportSecretsCommands`: a literal secret `API_KEY` → lines with `security add-generic-password -s hac -a API_KEY -w` and `secret-tool store --label='hac API_KEY' service hac account API_KEY`; an env secret → «задайте переменную окружения GITHUB_TOKEN».
  - `TestReportInert`: `.mcp.json`, `.claude/settings.json`, `.codex/config.toml` present → listed, with the advice to delete them in the same PR, and the host guard paragraph showing `render.GuardCommand` in `.claude/settings.json` / `.codex/hooks.json` form.
  - `TestReportNextSteps`: always `hac lock`, `hac plan`, `hac up`; `hac mcp login <агент> <имя>` per OAuth server; `hac egress suggest` when a server has unknown network.
  - `TestReportNoSecretValues` (**Review Focus 1**): built from the Task 2 secret fixtures, neither `Markdown()` nor `Summary()` contains a literal.

- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/importer/ -run TestReport` — Expected: FAIL.

- [ ] **Step 3: Implement.**

- [ ] **Step 4: Run** the tests, then the full suite — Expected: PASS / all ok.

- [ ] **Step 5: Commit** `feat(import): import report`.

### Task 9: `hac import` command

**Files:**
- Create: `internal/cli/import.go`, `internal/cli/import_test.go`, `internal/cli/testdata/import/` (a repo and a home)
- Modify: `internal/cli/cli.go` (register), `internal/cli/init_templates.go` (use `render.GuardCommand`)

**Interfaces:**
- Consumes: everything in `importer`; `Deps.Home`, `Deps.HostCmd`, `Deps.TTY`, `Deps.Stdin`; a new `Deps.Registry importer.Registry` (default `importer.HTTPRegistry(http.DefaultClient, "", "")`).
- Produces: `hac import [--home <path>] [--force] [--non-interactive] [--offline]`.

- [ ] **Step 1: Write the failing tests** (`RunWith` with a temp copy of `testdata/import`, a fake registry and `HostCmd`):
  - `TestImportWritesDrafts`: exit 0; `harness.yaml`, `harness.local.yaml`, `harness/hooks/pre_tool-1.sh` (mode 0755), `hac-import-report.md` exist; `.gitignore` gains `harness.local.yaml`, `harness/local/`, `hac-import-report.md` once (run twice with `--force` → no duplicates); `policy.Resolve(os.DirFS(dir))` returns no violations (fixture command servers already live under `harness/tools/`; `hac validate` itself also wants `harness.lock`, which only `hac lock` writes).
  - `TestImportSourcesUntouched`: hashes of every source file before and after are equal.
  - `TestImportRefusesExisting`: with `harness.yaml` present → exit non-zero, message names `--force`; with `--force` → `harness.import.yaml` and `harness.local.import.yaml` written, `harness.yaml` unchanged.
  - `TestImportNonInteractive`: `TTY: false` → no prompt read from stdin, personal secret server placed in team with its comment, untracked files only in the report.
  - `TestImportOffline`: `--offline` with a registry that fails the test if called.
  - `TestImportNoSecretValues` (**Review Focus 1**, end to end): the fixture home holds `ghp_…` and `sk-ant-…` literals; no file under the repo after import (walk all files except the source fixtures) and neither stdout nor stderr contains them.
  - `TestImportSummary`: stdout ends with the report path and the next steps.

- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/cli/ -run TestImport` — Expected: FAIL.

- [ ] **Step 3: Implement `addImport(root, &dir, d, stdout, stderr)`** in `import.go`: build `os.DirFS(repo)` and `os.DirFS(home)`; `git ls-files --others --exclude-standard` and `git ls-files --others --ignored --exclude-standard` (through `exec`, no shell); the terminal `Asker` prints the question and numbered options to stderr and reads a number from `d.Stdin` (empty line = default); copy chosen personal files; write files atomically (`writeAtomic`); validate with `policy.Resolve` over the written drafts (with `--force`, over a `fstest.MapFS` that maps the `.import.yaml` drafts to the normal names); write the report; print the summary.

- [ ] **Step 4: Run** the tests, then `GOTOOLCHAIN=local go test ./...` — Expected: PASS / all ok.

- [ ] **Step 5: Commit** `feat(cli): hac import`.

### Task 10: e2e, docs

**Files:**
- Create: `e2e/z_import_test.go`, `e2e/testdata/import-repo/` (`.mcp.json` with an npm server and a script server under `harness/tools/`, `.claude/settings.json` with a PreToolUse hook, `.codex/config.toml` with a url server, an untracked `local.conf`)
- Modify: `README.md` (section «Импорт существующего проекта»), spec §11 (subsection «План 5b-2»)

- [ ] **Step 1: Write the e2e test** `TestImportThenUp`: copy `import-repo` to a temp git repo, run `hac import --non-interactive` with `HOME` pointing to an empty home, then `hac lock`, `hac validate` and `hac plan` — each exits 0 (lock uses the host `npm` as in plan 5b-1). The sandbox is not brought up (5b-1 already covers package MCPs live).
- [ ] **Step 2: Run** e2e (`HAC_E2E_PROXY_CA=$HOME/.ccr/ca-bundle.crt GOTOOLCHAIN=local go test -count=1 -tags e2e ./e2e/ -v -timeout 30m`) — Expected: the earlier tests plus `TestImportThenUp` pass; the registry check skips as before.
- [ ] **Step 3: README:** what import reads and where each source goes (the §5.1 table in short), that it never changes the originals, the flags, the report sections, the secrets commands, and the manual acceptance: import of a real project (Artemii's), then `hac lock`, `hac plan`, `hac up`.
- [ ] **Step 4: Spec §11:** what was implemented, the decisions above, and every ruling made while executing.
- [ ] **Step 5: Run** the full unit suite. Commit: `test(e2e): hac import; docs`.
