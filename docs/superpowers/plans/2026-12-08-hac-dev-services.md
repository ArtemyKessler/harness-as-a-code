# Sandbox services, app_env, agent_env and `hac exec --secrets` Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The project's code in the sandbox gets working dev dependencies (sandbox services with generated passwords, `app_env`), explicit dev secrets (`agent_env`), and the human can run one-off commands with real secrets in a separate container (`hac exec --secrets`).

**Architecture:** New team-only fields in `spec.Harness` (`services`, `generated`, `app_env`, `agent_env`, `exec`) are checked by `policy`, pinned by `lock` (`images["service:<name>"]`) and summarized by `plan`. `hac up` creates generated values once in `<StateDir>/generated/`, writes env files to `<StateDir>/env/` and `sandbox.Compose` renders service containers on their own internal networks plus a profile-only `exec` service with its own Envoy component. An in-container TCP forwarder (`HAC_FORWARDS`) serves `services.*.forward`. `hac exec --secrets` gates on the clone's state, then runs `docker compose run` with secret values passed through the process environment only.

**Tech Stack:** Go 1.24 (`GOTOOLCHAIN=local`), docker compose v2, Envoy (existing image), `gopkg.in/yaml.v3`. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-08-hac-dev-services-design.md` (§4 model, §5 exec, §6 import, §7 policy, §8 tests).

## Global Constraints

- Go stays 1.24, every command with `GOTOOLCHAIN=local`; no new modules.
- No generated value, `agent_env` value or `exec` secret value in `compose.yaml`, `harness.yaml`, `harness.lock`, `plan` output, audit journal, argv of any process, or the import report (§2 anti-goals).
- `services`, `generated`, `app_env`, `agent_env`, `exec` are team-only: in `harness.local.yaml` they are `team.field`-style violations (rule `local.field`) (§4, §7).
- Services: `cap_drop: ALL`, `no-new-privileges:true`, `cap_add` exactly `CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID`, no `ports`, no bind mounts, no egress, no Envoy (§4.1).
- Generated value: 32 chars from `[A-Za-z0-9]`, `crypto/rand`, file `<StateDir>/generated/<name>` mode 0600, dir 0700 (§4.2).
- Service names `[a-z][a-z0-9-]*`, not `agent`, `exec`, `ssh-relay`, and not starting with `mcp-`, `egress-`, `tcp-`, `svc-` (§4.1).
- `${gen.<name>}` is the only `$` form allowed in `services.*.env` and `app_env` (§4.2).
- `exec.secrets` and `agent_env` names match `^[A-Z_][A-Z0-9_]*$`; `app_env`, `agent_env`, `exec.secrets` names are pairwise disjoint and none is reserved (§4.3, §4.5, §7).
- Reserved env names: `HAC_*`, `GIT_*`, `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` (any case), `NODE_EXTRA_CA_CERTS`, `REQUESTS_CA_BUNDLE`, `SSL_CERT_FILE`, `PIP_CERT`, `CARGO_HTTP_CAINFO`, `HOME`, `PATH`, `USER`.
- User-facing text of new commands in English like the rest of hac's CLI; README and spec sections in Russian.

## Decisions this plan adds (the spec leaves them to the builder)

- **Env files** are written as `KEY='value'` lines (compose dotenv treats single-quoted values literally, no `${}` interpolation). A value containing `'`, `\n` or `\r` is refused with an error that names the variable, never the value. Generated values never hit this.
- **`exec` component egress** = agent egress + `exec.network`; no registries (installs happen through the agent, `volumes:` are shared). `extra_hosts: ["host.docker.internal:host-gateway"]` is set on `egress-exec` and `tcp-exec` only when a `exec.network` entry has host `host.docker.internal`.
- **The `exec` component and service exist only when `exec.secrets` is non-empty.** `hac exec` without `--secrets` is unchanged.
- **Unseen-commit gate** is computed in the clone: `git rev-list --count HEAD --not --remotes=host`, after `autoFetch`; together with `unsavedWork` (dirty, stash, detached). Any hit → prompt `run with real secrets anyway? [y/N]` on a TTY, refusal without TTY unless `--yes`.
- **`forward` listeners** live in the agent container's `sandbox-init` process (goroutines) and in the new in-container `hac secret-exec` wrapper; both read `HAC_FORWARDS=<local>=<service>:<port>,...`.
- **`hac reset <service>`**: `compose rm -sf <service>`, `docker volume rm <project>-svc-<service>`, `compose up -d --wait <service>`. Refused for a service without `data` (nothing to reset beyond a restart; it prints that and restarts).
- **`hac up` fails** on an `agent_env` name with no source (rule `secrets.missing`, same text form as MCP secrets) and on an empty value.

## Review Focus

1. **A generated or secret value appearing anywhere it must not** (compose, plan JSON, audit, argv, `docker inspect` of the agent for exec secrets). Tests in Tasks 4, 5, 8, e2e in Task 10.
2. **Changing `generated` after the database volume exists** (name added, removed): added names are created, existing values are untouched, removed names stay on disk until `down --volumes`. Test in Task 4.
3. **`hac exec --secrets` without a TTY and with a dirty clone**: refuses with exit code 1 and the list of reasons, runs nothing. Test in Task 8.
4. **A service that never becomes healthy**: `hac up` fails naming the service and printing the last 50 lines of its log, without tearing down the sandbox's volumes. Test in Task 7 (fake docker).
5. **Two services forwarding the same local port, or a forward to port 2222**: policy violation before anything starts. Test in Task 1.

---

### Task 1: Model and policy

**Files:**
- Modify: `internal/spec/types.go`, `internal/spec/merge.go` (team-only checks, `clone`)
- Create: `internal/policy/devenv.go`, `internal/policy/devenv_test.go`, `internal/spec/devenv_test.go`

**Interfaces:**
- Produces:
  - `type Service struct { Image string \`yaml:"image"\`; Env map[string]string \`yaml:"env"\`; Ready []string \`yaml:"ready"\`; Data string \`yaml:"data"\`; Forward []string \`yaml:"forward"\` }`
  - `type Exec struct { Secrets []string \`yaml:"secrets"\`; Network []string \`yaml:"network"\` }`
  - `Harness` fields: `Services map[string]Service \`yaml:"services"\``, `Generated []string \`yaml:"generated"\``, `AppEnv map[string]string \`yaml:"app_env"\``, `AgentEnv []string \`yaml:"agent_env"\``, `Exec Exec \`yaml:"exec"\``.
  - `type Forward struct { Local, Port int }`; `func ParseForward(s string) (Forward, error)` (`"5434:5432"`, both 1..65535).
  - `var GenRef = regexp.MustCompile(\`\$\{gen\.([a-z0-9_]+)\}\`)` in `spec`; `func ExpandGen(tmpl string, gen map[string]string) string`.
  - `policy.checkDevEnv(e spec.Harness) []spec.Violation`, called from `policy.Check`.
  - Rule ids: `service.name`, `service.image`, `service.path` (`data` must be absolute), `service.forward`, `gen.ref`, `gen.dollar`, `env.reserved`, `env.secret-literal`, `env.overlap`, `env.name`, `exec.network` (via `spec.ParseDest`).

- [ ] **Step 1: Write failing tests**
  - `TestDevEnvParse`: the §4 YAML example from the spec loads into the new fields (`Services["db"].Forward == ["5434:5432"]`, `Exec.Secrets == [LEGACY_DATABASE_URL FACEIT_API_KEY]`).
  - `TestDevEnvTeamOnly`: each of the five fields in `harness.local.yaml` → violation rule `local.field` with path = the field name.
  - `TestDevEnvPolicy` (table): `${gen.nope}` → `gen.ref`; `pass$HOME` → `gen.dollar`; `sk-proj-` + 24 alnum in `app_env` → `env.secret-literal`; `app_env: {HTTP_PROXY: x}` and `agent_env: [HAC_X]` → `env.reserved`; same name in `app_env` and `exec.secrets` → `env.overlap`; `exec.secrets: [lower]` → `env.name`; service names `Agent`, `exec`, `mcp-db`, `svc-x` → `service.name`; `data: rel/path` → `service.path`; two services with `forward: ["5434:5432"]` → `service.forward`; `forward: ["2222:22"]` → `service.forward`; empty `image` → `service.image`; `exec.network: ["bad host"]` → `exec.network`. The §4 example itself → no violations.
  - `TestExpandGen`: `postgresql://u:${gen.owner}@db:5432/x` with `{owner: abc}` → `postgresql://u:abc@db:5432/x`.
- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/spec/ ./internal/policy/ -run 'DevEnv|ExpandGen'` — Expected: FAIL (undefined fields).
- [ ] **Step 3: Implement** the types, `ParseForward`, `ExpandGen`, team-only checks in `Merge` next to the `workspace` check, `clone` copies of the new maps/slices, and `checkDevEnv`. Reuse `policy.SecretLiteral` and `secretEnv`-free name checks (`envName`).
- [ ] **Step 4: Run** the same command — Expected: PASS; then `GOTOOLCHAIN=local go test ./...` — PASS.
- [ ] **Step 5: Commit** `feat(spec): services, generated, app_env, agent_env, exec fields and policy`.

### Task 2: Lock pins for service images

**Files:** Modify `internal/lock/generate.go`, `internal/lock/verify.go`; Test `internal/lock/generate_test.go`, `internal/lock/verify_test.go`

**Interfaces:**
- Consumes: `spec.Harness.Services`.
- Produces: `lock.Images["service:<name>"] = ImagePin{Ref, Digest}` with the same rules as `mcp:<name>` (digest in ref, keep previous pin, else `res.Digest`). Factor the MCP image branch into `func pinImage(key, ref string, prev *Lock, res Resolvers, upgrade bool) (ImagePin, error)`.

- [ ] **Step 1: Failing tests** `TestGenerateServiceImage` (fake resolver returns `sha256:` + 64×`a`; pin present; second run without upgrade calls no resolver), `TestVerifyServiceImageStale` (lock lacks `service:db` → violation rule `lock.stale`, same as a missing MCP image pin).
- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/lock/` — FAIL.
- [ ] **Step 3: Implement** `pinImage`, the services loop in `Generate`, the check in `Verify`.
- [ ] **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** `feat(lock): pin sandbox service images`.

### Task 3: Plan snapshot

**Files:** Modify `internal/plan/snapshot.go`; Test `internal/plan/plan_test.go`

**Interfaces:**
- Produces Snapshot fields: `Services map[string]string \`json:"services"\`` (name → `image@digest` or `image`), `ServiceData map[string]string`, `Generated []string`, `AppEnv map[string]string` (templates, `${gen.*}` unexpanded), `AgentEnv []string`, `ExecSecrets []string`; `Egress["exec"]` when the exec component exists. Flatten keys: `service:<n>`, `service-data:<n>`, `generated:<n>`, `app-env:<K>`, `agent-env:<K>`, `exec-secret:<K>`, `egress:exec:<host>`.
- `FormatText` prints after the change lines: `warning: agent_env: <names> are real secrets visible to the agent: dev accounts only, revocable` when `AgentEnv` is non-empty, and `note: exec.secrets <names> reach only hac exec --secrets, never the agent` when `ExecSecrets` is non-empty.

- [ ] **Step 1: Failing tests** `TestSnapshotDevEnv` (keys above appear for the §4 example; `app-env:DATABASE_URL` value contains `${gen.owner}`), `TestPlanAgentEnvWarning` (text output contains the warning line), `TestDiffAgentEnvAdded` (`+ agent-env:OPENAI_API_KEY`).
- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/plan/` — FAIL.
- [ ] **Step 3: Implement.** The exec egress comes from the same function Task 5 adds (`sandbox.ExecEgress`); until Task 5 compute it here from `e.Network.Egress` + `e.Exec.Network` and switch to `sandbox.ExecEgress` in Task 5.
- [ ] **Step 4: Run** — PASS. **Step 5: Commit** `feat(plan): services, app_env, agent_env and exec in the plan`.

### Task 4: Generated values and env files

**Files:** Create `internal/cli/devenv.go`, `internal/cli/devenv_test.go`

**Interfaces:**
- Produces:
  - `func ensureGenerated(stateDir string, names []string) (map[string]string, error)` — reads existing `<stateDir>/generated/<name>`, creates missing ones, never rewrites or deletes.
  - `func envFile(vars map[string]string) ([]byte, error)` — sorted `KEY='value'\n` lines; error `env <KEY>: value contains a quote or newline`.
  - `func writeDevEnv(ctx context.Context, p sandboxPaths, d Deps, e spec.Harness, stdout io.Writer) error` — `ensureGenerated`, resolves each `agent_env` name with `resolveSecret` (missing source → `violation(stdout, "secrets.missing", "agent_env", ...)`, empty → same rule), writes `<state>/env/agent.env` (app_env expanded + agent_env), `<state>/env/exec.env` (same content), `<state>/env/svc-<name>.env` (service env expanded), all 0600 in a 0700 dir, removing stale `svc-*.env` first.
  - `const GeneratedDir = "generated"`, `const EnvDir = "env"`.

- [ ] **Step 1: Failing tests**
  - `TestEnsureGeneratedStable`: two calls return equal values; each value matches `^[A-Za-z0-9]{32}$`; file mode 0600.
  - `TestEnsureGeneratedAddsOnly`: after a call with `[a]`, a call with `[a b]` keeps `a`, adds `b`; a call with `[b]` leaves the `a` file in place.
  - `TestEnvFileQuoting`: `{X: "a$HOME b"}` → `X='a$HOME b'\n`; `{Y: "it's"}` → error that contains `Y` and not `it's`.
  - `TestWriteDevEnvAgentEnvMissing`: `agent_env: [OPENAI_API_KEY]` without a source → exit violation with `secrets.missing`, output names `OPENAI_API_KEY`, no files written.
  - `TestWriteDevEnvContent`: with `Getenv` fake `OPENAI_API_KEY=k1`, `agent.env` contains `DATABASE_URL='postgresql://merlin_cs_owner:<gen owner>@db:5432/merlin_cs'` and `OPENAI_API_KEY='k1'`; `svc-db.env` contains `POSTGRES_PASSWORD='<gen pg_admin>'`.
- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/cli/ -run 'Generated|EnvFile|DevEnv'` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — PASS. **Step 5: Commit** `feat(up): generated values and env files`.

### Task 5: Compose: services, env files, exec service

**Files:** Modify `internal/sandbox/compose.go`, `internal/sandbox/components.go`; Test `internal/sandbox/compose_test.go`, `internal/sandbox/components_test.go`, golden `internal/sandbox/testdata/compose-services.golden.yaml`

**Interfaces:**
- Consumes: Task 1 types, env file paths from Task 4.
- Produces:
  - `type ServiceSpec struct { Name, Image string /* ref@digest */; Ready []string; Data string }`
  - `Inputs` gains `Services []ServiceSpec` (sorted by Name), `EnvFiles bool` (agent/exec use `<StateDir>/env/agent.env` / `exec.env`), `Forwards []string` (`"<local>=<svc>:<port>"`), `Exec bool`.
  - `func ExecEgress(e spec.Harness) []string` (agent egress + `exec.network`, de-duplicated like `agentEgress`); `Components` appends `Component{Service: "exec"}` last when `len(e.Exec.Secrets) > 0`.
  - Compose details:
    - service `<name>`: `image`, `env_file: [<state>/env/svc-<name>.env]`, network `svc-<name>` (internal) only, hardening + `cap_add` from Global Constraints, `restart: unless-stopped`, label `dev.hac.role: service`, healthcheck `{test: ["CMD", ready...], interval: 5s, timeout: 3s, retries: 60}` when `Ready` set, volume `{type: volume, source: svc-<name>, target: Data}` with top-level volume name `<project>-svc-<name>` when `Data` set.
    - agent: joins every `svc-<name>`; `env_file: [<state>/env/agent.env]` when `EnvFiles`; service names added to `NO_PROXY`; `HAC_FORWARDS` env when `Forwards` non-empty.
    - `exec` (when `Exec`): image and build as agent, `profiles: ["exec"]`, user `agent`, working dir `/workspace`, clone volume, `volumes:` named volumes, `/host-repo` ro bind (needed by `harness-check`), networks `exec-egress` (+ `exec-tcp`) and every `svc-<name>`, `env_file: [<state>/env/exec.env]`, proxy env for `exec`, `HAC_FORWARDS`, entrypoint `["/usr/local/lib/hac/hac", "secret-exec", "--"]`. No ssh, auth, config, PKI mounts.
    - `egress-exec`/`tcp-exec` get `extra_hosts` per Decisions.

- [ ] **Step 1: Failing tests** `TestComposeServicesGolden` (golden for the §4 example with `Exec: true`), `TestComposeServiceHardening` (no `ports`, no `bind` volumes, `cap_add` exactly the five, networks only `svc-db`), `TestComposeNoValues` (compose bytes contain no generated value and no `agent_env` value from a fake state dir), `TestComposeExecHostGateway` (`exec.network: [host.docker.internal:5433]` → `extra_hosts` on `egress-exec` and `tcp-exec`, not on `egress-agent`), `TestComponentsExecOnlyWithSecrets`.
- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/sandbox/` — FAIL.
- [ ] **Step 3: Implement**; switch Task 3's exec egress to `sandbox.ExecEgress`.
- [ ] **Step 4: Run** `GOTOOLCHAIN=local go test ./internal/sandbox/ ./internal/plan/` — PASS (update other goldens only where the agent gains nothing when the new fields are empty: existing goldens must stay byte-identical).
- [ ] **Step 5: Commit** `feat(sandbox): service containers, env files and the exec service`.

### Task 6: In-container forwarder and `secret-exec`

**Files:** Create `internal/incontainer/forward.go`, `internal/incontainer/forward_test.go`, `internal/incontainer/secretexec.go`, `internal/incontainer/secretexec_test.go`; Modify `internal/incontainer/initproc.go`, `internal/cli/incontainer_unix.go`

**Interfaces:**
- Produces:
  - `const ForwardsEnv = "HAC_FORWARDS"`; `func ParseForwards(v string) ([]ForwardRule, error)`; `type ForwardRule struct { Local int; Target string /* host:port */ }`.
  - `func StartForwards(ctx context.Context, rules []ForwardRule, logw io.Writer) error` — listens on `127.0.0.1:<Local>`, copies both directions per connection, logs dial errors (no exit).
  - `SandboxInit` starts forwards from `HAC_FORWARDS` before sshd.
  - `func SecretExec(ctx context.Context, args []string, stdout, stderr io.Writer) int` — runs `CheckClone(render.Workspace, HostRepoDir, WorkspaceVolumes())`; any path → prints them and returns 3; then `StartForwards`, then runs args as a child with inherited env and stdio, returns its exit code.
  - Hidden command `hac secret-exec -- <cmd>`.

- [ ] **Step 1: Failing tests** `TestParseForwards` (`5434=db:5432,6380=cache:6379` → two rules; `x=db:1` → error), `TestStartForwardsCopies` (echo server on a random port, forward from another random port, round trip `ping`), `TestSecretExecRefusesUnacceptedHarness` (temp clone with a changed `CLAUDE.md` like `clonecheck_test.go` → code 3, command not run: marker file absent).
- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/incontainer/ -run 'Forward|SecretExec'` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — PASS. **Step 5: Commit** `feat(incontainer): port forwards and secret-exec wrapper`.

### Task 7: `hac up`, `hac reset`, `hac down --volumes`

**Files:** Modify `internal/cli/sandbox.go`, `internal/cli/sandbox_cmds.go`, `internal/docker/docker.go`; Test `internal/cli/sandbox_test.go` (fake docker as in existing tests)

**Interfaces:**
- Consumes: `writeDevEnv` (Task 4), `Inputs.Services/EnvFiles/Forwards/Exec` (Task 5).
- Produces:
  - `prepare` fills `ServiceSpec` from `e.Services` with `image@<lock digest>` and pulls nothing new (compose pulls service images on `up`; `hac up` runs `compose pull <services>` before `up`).
  - `up` calls `writeDevEnv` after `writeSecrets`. On `compose up --wait` failure, for each service whose health is not `healthy`: print `service <name> is not ready; last log lines:` and `compose logs --tail 50 <name>`.
  - `hac reset <service>` per Decisions; unknown name → error listing declared services.
  - After a successful `up` with non-empty `agent_env`: `audit.Append(hostLog(dir), ...)` event body `agent_env`, attributes `hac.agent_env` (comma-joined names) and `hac.agent_env_sources` (`sha256:` of the sorted `name=<source kind>:<env name|file path|keychain service/account>` lines; no values) (spec §4.5).
  - `down --volumes` additionally removes `<state>/generated` and `<state>/env` after compose `down --volumes`.
  - `docker.IO` gains `Env []string` (appended to `os.Environ()` by `execRunner`; fakes record it).

- [ ] **Step 1: Failing tests** `TestUpWritesDevEnv` (fake docker; env files exist; compose has service `db`), `TestUpServiceNotReady` (fake `compose up --wait` fails, `ps` reports `db` unhealthy → stdout has `service db is not ready` and a `logs --tail 50 db` call; no `down --volumes` call), `TestResetService` (calls in order: `rm -sf db`, `volume rm <project>-svc-db`, `up -d --wait db`), `TestDownVolumesRemovesGenerated`, `TestUpAuditsAgentEnvNames` (journal has `OPENAI_API_KEY`, not its value).
- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/cli/ -run 'DevEnv|NotReady|Reset|RemovesGenerated|AuditsAgentEnv'` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run**, then `GOTOOLCHAIN=local go test ./...` — PASS. **Step 5: Commit** `feat(cli): services in up, hac reset, down --volumes clears generated values`.

### Task 8: `hac exec --secrets`

**Files:** Create `internal/cli/execsecrets.go`, `internal/cli/execsecrets_test.go`; Modify `internal/cli/sandbox_cmds.go` (flags on `exec`)

**Interfaces:**
- Consumes: `resolveSecret`, `autoFetch`, `unsavedWork`, `inClone`, `docker.IO.Env`, `audit.Append(hostLog(dir), ...)`.
- Produces: `exec` flags `--secrets NAME[,NAME...]` (repeatable string slice) and `--yes`. `func execWithSecrets(ctx context.Context, dir string, d Deps, names []string, yes bool, args []string, stdout, stderr io.Writer) error`:
  1. names ⊆ `e.Exec.Secrets`, else error `secret <NAME> is not in exec.secrets of harness.yaml`.
  2. resolve every value (missing source → `secrets.missing` with the line to add to `harness.local.yaml`).
  3. `autoFetch`; reasons = `unsavedWork(...)` + `N commit(s) in the agent's clone that are not on any host branch` when the rev-list count > 0. Reasons non-empty: TTY → prompt (default no); no TTY and no `--yes` → print reasons and exit 1.
  4. `docker compose run --rm -T|-it --use-aliases -e NAME... exec <args>` with `docker.IO.Env = ["NAME=value", ...]`.
  5. `audit.Append` event body `exec --secrets`, attributes `hac.secrets` (comma-joined names), `hac.command` (args[0]), `hac.exit_code`.

- [ ] **Step 1: Failing tests** `TestExecSecretsUndeclared`, `TestExecSecretsNoTTYDirty` (fake `status --porcelain` output non-empty, no TTY, no `--yes` → exit 1, no `compose run` call), `TestExecSecretsArgvHasNoValue` (secret value `v-123` never in any recorded argv; present in the recorded `IO.Env`; argv contains `-e FACEIT_API_KEY`), `TestExecSecretsAudit` (journal line has the names and no value).
- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/cli/ -run ExecSecrets` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — PASS. **Step 5: Commit** `feat(cli): hac exec --secrets in a one-shot exec container`.

### Task 9: `hac import`: services and .env.example

**Files:** Create `internal/importer/compose.go`, `internal/importer/compose_test.go`, fixtures `internal/importer/testdata/repo/docker-compose.yml`, `internal/importer/testdata/repo/.env.example` (the merlin-cs example from spec §1 with a `db` service publishing `127.0.0.1:5434:5432`); Modify `internal/importer/draft.go`, `internal/importer/report.go`, `internal/cli/import.go`

**Interfaces:**
- Produces:
  - `func ReadCompose(repo fs.FS) (ComposeDraft, []Note)` — first of `compose.yaml`, `compose.yml`, `docker-compose.yaml`, `docker-compose.yml`. `type ComposeDraft struct { Services map[string]spec.Service; Generated []string; Published map[int]ServicePort /* host port → service, container port */ }`, `type ServicePort struct { Service string; Port int }`.
  - Env values whose key matches `policy.SecretEnvName` become `${gen.<service>_<lower key>}` names (non-alnum → `_`); `healthcheck.test` (`CMD`/`CMD-SHELL` forms) → `ready` (`CMD-SHELL x` → `[sh, -c, x]`); first named volume target → `data`. `ports`, `build`, bind mounts, `privileged`, `cap_add`, services without `image` → notes.
  - `func SuggestEnv(example []byte, cd ComposeDraft) (appEnv map[string]string, notes []Note)` — a URL value with host `localhost`/`127.0.0.1` and a port in `Published` → `app_env` with host/port rewritten to `<service>:<container port>` and a `CHANGE_ME`/empty password replaced by a new `${gen.<key lower>}` (added to `Generated`); every other key → a note suggesting `agent_env` (if `policy.SecretEnvName`) or `exec.secrets`, decided by the human.
  - `Inputs` gains `Compose ComposeDraft` and `AppEnv map[string]string`; `Build` writes `services`, `generated`, `app_env` with `# from <file>: <key>` comments.
- [ ] **Step 1: Failing tests** `TestReadComposeMerlin` (`db` with `image: postgres:16`, `POSTGRES_PASSWORD: ${gen.db_postgres_password}`, `ready: [pg_isready, -U, postgres]`, data `/var/lib/postgresql/data`, a note about `ports`), `TestSuggestEnvMerlin` (`DATABASE_URL` → `postgresql://merlin_cs_owner:${gen.database_url}@db:5432/merlin_cs`; `LEGACY_DATABASE_URL` (port 5433 not published) and `FACEIT_API_KEY` → notes; no `CHANGE_ME` in any output), `TestBuildDevEnvValidates` (draft passes `policy.Resolve` without dev-env violations).
- [ ] **Step 2: Run** `GOTOOLCHAIN=local go test ./internal/importer/ ./internal/cli/ -run 'Compose|SuggestEnv|DevEnvValidates|Import'` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** — PASS; `GOTOOLCHAIN=local go test ./...` — PASS. **Step 5: Commit** `feat(import): draft services and app_env from docker compose and .env.example`.

### Task 10: e2e and documentation

**Files:** Create `e2e/z_services_test.go`, `e2e/testdata/services-repo/` (harness with `services.db` = `mirror.gcr.io/library/postgres:16`, `generated`, `app_env.DATABASE_URL`, `forward: ["5434:5432"]`, `agent_env: [DEV_KEY]`, `exec.secrets: [REAL_KEY]`, `exec.network: [host.docker.internal:<port of a host TCP listener>]`); Modify `README.md` (section «Сервисы песочницы и секреты кода»), spec §12 «Реализация».

- [ ] **Step 1: Write the e2e tests**:
  - `TestServicePostgres`: `hac exec -- psql "$DATABASE_URL" -c 'create table t(x int)'` succeeds; `hac down` + `hac up` → table exists; `hac reset db` → table gone; `psql -h 127.0.0.1 -p 5434` works (forward); `docker inspect` of `db` shows no published ports; from `db`, `getent hosts example.com` or a TCP dial out fails.
  - `TestAgentEnv`: `DEV_KEY` (host env source) visible via `hac exec -- printenv DEV_KEY`; absent from `.hac/compose.yaml`; with the source removed `hac up` exits non-zero with `secrets.missing`.
  - `TestExecSecrets`: `hac exec --secrets REAL_KEY --yes -- printenv REAL_KEY` prints the value; `hac exec -- printenv REAL_KEY` prints nothing; the exec container reaches the host listener, `hac exec -- <dial>` from the agent does not.
- [ ] **Step 2: Run** `HAC_E2E_PROXY_CA=$HOME/.ccr/ca-bundle.crt GOTOOLCHAIN=local go test -count=1 -tags e2e ./e2e/ -run 'Service|AgentEnv|ExecSecrets' -v -timeout 30m` — Expected: PASS (on Linux the host listener binds the docker bridge address, per spec §5).
- [ ] **Step 3: Full e2e** same command without `-run` — Expected: all pass except the known `HAC_E2E_INTERNET` skip.
- [ ] **Step 4: Docs**: README section with the merlin-cs example, the `forward` fallback, `agent_env` conditions, `exec --secrets` with the gate; spec gets §12 «Реализация» listing the plan's decisions.
- [ ] **Step 5: Commit** `test(e2e): sandbox services, agent_env, exec --secrets; docs`.
