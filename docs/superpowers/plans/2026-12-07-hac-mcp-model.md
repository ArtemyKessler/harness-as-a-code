# Extended MCP Model (plan 5b-1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** MCP servers can come from npm/PyPI packages (with args/env), and from remote HTTP URLs (no auth, a static header via a relay container, or the agent's own OAuth). A built-in catalog and `hac egress suggest` help open the right hosts.

**Architecture:** The `spec.MCP` model gets four kinds: `image`, `command`, `package` and `url`. `hac lock` pins packages with a dependency lockfile under `harness/locks/`, using the host's npm/uv. `hac up` builds each package MCP into its own bridged container.
- **Relay:** a `url` MCP without OAuth runs as a relay container (`hac mcp-bridge --upstream`) that adds headers from secrets.
- **OAuth:** a `url` MCP with `auth: oauth` is rendered straight into the agents' managed MCP config. Its hosts join the agent's egress, and its tokens live in the developer's login volume.
- **Egress suggest:** `hac egress suggest` reads the denials that Envoy already logs.

**Tech Stack:** Go 1.24 (`GOTOOLCHAIN=local`), cobra, yaml.v3, Masterminds/semver, Docker compose, Envoy.

**Spec:** `docs/superpowers/specs/2026-12-07-hac-import-design.md` (§4, §6, §7, §9 item 1). `hac import` itself is plan 5b-2.

## Global Constraints

- Go stays 1.24: always `GOTOOLCHAIN=local`; no new module dependencies (`golang.org/x/crypto/x509roots/fallback` needs Go 1.26, so do not add it).
- Exactly one of `image`, `command`, `package`, `url` per MCP.
- Package syntax:
  - npm: `npm:<name>@<semver range>`, where `<name>` may be scoped `@scope/pkg` (split at the last `@` after index 0).
  - PyPI: `pypi:<name>[<PEP 440 specifier>]`, passed to uv unchanged.
- `auth` is one of `none` (default), `header` or `oauth`. `headers` is only allowed with `auth: header`. `auth: oauth` is team layer only.
- `url` must be `https://`.
- `env` keys must not overlap `secrets`. An `env` key matching `(?i)(TOKEN|KEY|SECRET|PASSWORD)` is violation `mcp.env-secret`.
- Lockfiles live in `harness/locks/mcp-<name>/`, hold `package.json` + `package-lock.json` (npm) or `requirements.txt` (PyPI), and are hashed into lock `files`.
- No secret value in compose, Dockerfiles, `docker inspect`, plan output or audit. Header templates hold only `${NAME}` placeholders.
- The deny-by-default egress stays. Nothing opens a host without a declaration edit.
- Docs (README, spec §11) are written in Russian, like the existing ones.
- Unit tests: `GOTOOLCHAIN=local go test ./...`. e2e: see `/channel_private/e2e-environment.md` (`HAC_E2E_PROXY_CA=$HOME/.ccr/ca-bundle.crt GOTOOLCHAIN=local go test -count=1 -tags e2e ./e2e/ -v -timeout 30m`).

## Deviations from the spec decided in this plan

- **Spec §4.1, which pinned images for package runtimes:** npm packages build on the agent base instead, which is already pinned and has node, can be set by the team, and carries the build proxy CA in e2e. PyPI uses a `UVImage` constant pinned in hac, like `EnvoyImage`. Neither image gets a lock entry.
- **Spec §4.1, "the package manager runs in the runtime image through Docker":** `hac lock` uses the host's `npm`/`uv` instead. That needs no Docker for `lock` and uses the developer's registry settings. Without the tool, it fails with a clear message.
- **New optional `bin` field:** for packages whose executable name differs from the package name.

## Review Focus

1. **A header placeholder naming an undeclared secret** (`Bearer ${TYPO}`): validate must fail with `mcp.auth`, not send an empty token. Test in Task 3.
2. **A `harness/locks/` file edited by hand or deleted:** `hac up` refuses with a lock violation, and `hac lock` without `--upgrade` regenerates only what is missing. Test in Task 4.
3. **The relay forwarding the agent's own `Authorization` header** or an upstream redirect to another host: the relay overwrites the configured headers, and a cross-host redirect is not followed. Test in Task 6.
4. **An Envoy log line that is malformed, or a denial for an `mcp-<name>` service that the declaration no longer has:** `egress suggest` skips or labels it and does not crash or write a bad YAML key. Test in Task 9.
5. **A personal `package` without an exact version** (`npm:x@^1`): plan fails with `local.unpinned`, it is not built unpinned. Test in Task 3.

---

### Task 1: Verify agent facts for remote MCP OAuth

**Files:**
- Create: `docs/superpowers/plans/notes/2026-12-07-mcp-oauth-facts.md`

**Interfaces:**
- Produces:
  - the Codex config key and value that store MCP OAuth tokens in a file, and that file's path under `~/.codex`, read from `codex` 0.174+ `--help`/docs/binary strings;
  - the Claude Code fields for an HTTP server in `managed-mcp.json` (`type`, `url`; whether OAuth needs anything else).
  - Tasks 7 and 8 use these exact names.

- [ ] **Step 1:** Install the CLIs in a scratch dir: `npm i --prefix /tmp/agentcli @openai/codex @anthropic-ai/claude-code`. Then record:
  - `codex mcp login --help` and `codex mcp --help`;
  - `claude mcp login --help`;
  - the Codex `mcp_oauth_credentials_store` values and the credentials file name (`strings` on the codex binary, grep `credentials`, and the developers.openai.com config reference).
- [ ] **Step 2:** Write the facts file with the exact key names, file paths and the source of each fact. Anything you cannot confirm goes on a line `UNVERIFIED: …`; it becomes a manual acceptance item in Task 10.
- [ ] **Step 3:** Commit: `docs: agent facts for remote MCP OAuth`. Then remove `/tmp/agentcli`.

### Task 2: Spec model for package, url, args, env

**Files:**
- Modify: `internal/spec/types.go` (`MCP`), `internal/spec/load.go:72` (the one-kind check)
- Create: `internal/spec/mcpkind.go`, `internal/spec/mcpkind_test.go`

**Interfaces:**
- Produces:
  - `spec.MCP` fields:
    - `Package string \`yaml:"package"\``
    - `URL string \`yaml:"url"\``
    - `Auth string \`yaml:"auth"\``
    - `Headers map[string]string \`yaml:"headers"\``
    - `Args []string \`yaml:"args"\``
    - `Env map[string]string \`yaml:"env"\``
    - `Bin string \`yaml:"bin"\``: optional executable name, default npx-style for npm and `<name>` for PyPI.
  - `func (m MCP) Kind() string`, which returns `"image" | "command" | "package" | "url"`.
  - `type Package struct{ Eco, Name, Spec string }` (`Eco` is `"npm"` or `"pypi"`; `Spec` is the range or specifier, `""` if none).
  - `func ParsePackage(s string) (Package, error)`.
  - `func (p Package) Exact() bool`: true for npm when `Spec` is a plain semver version, and for PyPI when `Spec` is `==X` with no `*`.
  - Constants `AuthNone`, `AuthHeader`, `AuthOAuth`.

- [ ] **Step 1: Write failing tests**
  - `TestParsePackage`, a table:
    - `npm:@modelcontextprotocol/server-github@^2025.4` → `{npm, @modelcontextprotocol/server-github, ^2025.4}`;
    - `npm:left-pad` → `{npm, left-pad, ""}`;
    - `pypi:mcp-server-fetch==2025.4.7` → `{pypi, mcp-server-fetch, ==2025.4.7}`;
    - `pypi:mcp-server-fetch>=1,<2` → `{pypi, mcp-server-fetch, >=1,<2}`;
    - `cargo:x` → error;
    - `npm:` → error;
    - `npm:@scope` → error.
  - `TestPackageExact`: `npm:x@1.2.3` true, `npm:x@^1` false, `pypi:x==1.2` true, `pypi:x==1.*` false.
  - `TestLoadMCPKind`: YAML with `image` + `url` → `LoadError` containing `exactly one of image, command, package or url`. YAML with only `url` loads, and `Kind()=="url"`.
- [ ] **Step 2:** `GOTOOLCHAIN=local go test ./internal/spec/ -run 'Package|MCPKind'`. Expected: FAIL (undefined).
- [ ] **Step 3:** Implement the fields, `Kind`, `ParsePackage`, `Exact`. Replace the image/command check in `load.go` with a count of non-empty kinds, using the new message.
- [ ] **Step 4:** Run the tests. Expected: PASS. Then `GOTOOLCHAIN=local go test ./...`. Expected: PASS (existing goldens unchanged).
- [ ] **Step 5:** Commit: `feat(spec): package and url MCP kinds, args, env`.

### Task 3: Catalog and policy rules

**Files:**
- Create: `internal/mcpcatalog/catalog.go`, `internal/mcpcatalog/catalog_test.go`, `internal/policy/mcp_test.go`
- Modify: `internal/policy/policy.go`, `internal/spec/merge.go` (local rules)

**Interfaces:**
- Consumes: Task 2 types.
- Produces:
  - `mcpcatalog.Entry{Key, Hosts []string; Secrets []string; Auth string; Hint string}`;
  - `func mcpcatalog.ForPackage(eco, name string) (Entry, bool)`;
  - `func mcpcatalog.ForURL(rawURL string) (Entry, bool)`, matched by host;
  - `func mcpcatalog.ForMCP(m spec.MCP) (Entry, bool)`.

- [ ] **Step 1: Write failing tests**
  - `TestCatalogGitHub`: `ForPackage("npm","@modelcontextprotocol/server-github")` has `Hosts` containing `api.github.com` and `Secrets` containing `GITHUB_PERSONAL_ACCESS_TOKEN`.
  - `TestCatalogURLHost`: `ForURL("https://mcp.linear.app/mcp")` has `Auth=="oauth"`.
  - `TestCatalogEntriesValid`: every entry's hosts pass `spec.ParseDest`, and every key is unique.
  - In `internal/policy/mcp_test.go`, each case asserts the rule name in `Check`/`Merge` output:
    - `mcp.package`: `package: "cargo:x"`;
    - `mcp.url`: `url: http://x.test/mcp`;
    - `mcp.auth`: `headers` with `auth: none`;
    - `mcp.auth`: `auth: header` whose header has `${MISSING}`, where MISSING is not in `secrets`;
    - `mcp.auth`: `auth: bogus`;
    - `mcp.env-secret`: `env: {API_KEY: x}`;
    - `mcp.env-secret`: an `env` key also listed in `secrets`;
    - `local.egress`: personal `auth: oauth`;
    - `local.unpinned`: personal `package: npm:x@^1`;
    - `args`/`env` on a `url` MCP → `mcp.kind`.
  - `TestCatalogWarning`: a team package MCP from the catalog with no `network` produces `r.Warnings` containing `mcp.github: no network declared; catalog suggests api.github.com`.
- [ ] **Step 2:** Run `GOTOOLCHAIN=local go test ./internal/mcpcatalog/ ./internal/policy/ ./internal/spec/`. Expected: FAIL.
- [ ] **Step 3:** Fill the catalog with 12 to 20 entries.
  - Candidates: GitHub (npm server and `api.githubcopilot.com` remote), GitLab, filesystem (no hosts), fetch (PyPI; hint: any host), Postgres (hint: your DB host), Slack, Sentry (npm and `mcp.sentry.dev` OAuth), Linear, Notion, Atlassian, Context7 (npm and remote header), Playwright (hint: browser needs the sites it visits).
  - Check every host and secret name against the server's README or docs while writing it, and drop entries you cannot confirm.
  - Add the policy rules in `policy.Check` and the two local rules in `spec.Merge`. Add the catalog warning where `Resolved.Warnings` is built.
- [ ] **Step 4:** Run the tests. Expected: PASS. Then run the full suite.
- [ ] **Step 5:** Commit: `feat(policy): rules for package and url MCPs; MCP catalog`.

### Task 4: Lock pins packages

**Files:**
- Modify: `internal/lock/lock.go` (field, `Check`), `internal/lock/generate.go`, `internal/lock/verify.go`, `internal/lock/resolvers.go`, `internal/lock/fake_test.go`
- Create: `internal/lock/package_test.go`

**Interfaces:**
- Consumes: `spec.ParsePackage`.
- Produces:
  - `type PackagePin struct{ Package string \`json:"package"\`; Version string \`json:"version"\` }`. `Package` is the declared string.
  - Field `Packages map[string]PackagePin \`json:"packages,omitempty"\``, keyed `"mcp:<name>"`.
  - `Resolvers.Package func(p spec.Package) (version string, files map[string][]byte, err error)`. Files are keyed by base name (`package.json`, `package-lock.json` or `requirements.txt`).
  - The `Generate` signature becomes `Generate(r, fsys, prev, res, opt) (*Lock, map[string][]byte, error)`. The returned map is repo path → content, for lockfiles under `harness/locks/mcp-<name>/` that need writing.
  - `func LockDir(name string) string`, which returns `"harness/locks/mcp-" + name`.

- [ ] **Step 1: Write failing tests**
  - `TestGeneratePackageNew`: the fake resolver returns `1.4.2` and files. The lock has `Packages["mcp:gh"]=={npm:x@^1, 1.4.2}`, the returned files contain `harness/locks/mcp-gh/package-lock.json`, and `Files` has its sha256.
  - `TestGeneratePackageKeep`: prev has the same `Package` string and fsys has lockfiles matching prev `Files`. The resolver is not called (the fake fails if it is), and no files are returned.
  - `TestGeneratePackageMissingFile`: prev matches but `package-lock.json` is absent from fsys. The resolver is called once.
  - `TestGeneratePackageUpgrade`: with `Upgrade` the resolver is called.
  - `TestVerifyPackage`: `Verify` returns a violation if:
    - the declaration's package string differs from the pin;
    - a lockfile hash differs (hand edit);
    - a lockfile is missing.
  - Personal package MCPs are not pinned (Origin local).
- [ ] **Step 2:** Run `GOTOOLCHAIN=local go test ./internal/lock/`. Expected: FAIL.
- [ ] **Step 3:** Implement. Update the `lock.Generate` callers (`internal/cli/cli.go` lock command: write each returned file with `writeAtomic` after `mkdir -p`) and the tests. `Check` validates `Version` non-empty.
- [ ] **Step 4:** Run the tests and the full suite. Expected: PASS.
- [ ] **Step 5:** Commit: `feat(lock): pin package MCPs with lockfiles under harness/locks`.

### Task 5: Host package resolver

**Files:**
- Modify: `internal/lock/resolve/` (the `Default()` resolvers)
- Create: `internal/lock/resolve/package.go`, `internal/lock/resolve/package_test.go`

**Interfaces:**
- Consumes: `Resolvers.Package` (Task 4).
- Produces: `func Package(run func(dir string, name string, args ...string) error) func(spec.Package) (string, map[string][]byte, error)`, wired into `Default()` with `os/exec`.

- [ ] **Step 1: Write failing tests**
  - `TestNpmPackage`: a fake `run` writes `package-lock.json` with `packages["node_modules/x"].version = "1.4.2"` into `dir`. The result is version `1.4.2`, files `package.json` (`{"private":true,"dependencies":{"x":"1.4.2"}}`) and `package-lock.json`. Assert that `run` got `npm install --package-lock-only --ignore-scripts --save-exact x@^1`.
  - `TestPypiPackage`: a fake `run` writes `requirements.txt` containing `x==2.0.1 \` plus hash lines. The result is version `2.0.1`. Assert `uv pip compile --generate-hashes --universal -o requirements.txt requirements.in`, with `requirements.in` = `x>=2`.
  - `TestPackageToolMissing`: `run` returns `exec.ErrNotFound`. The error message says `hac lock needs npm on the host to pin npm:x@^1` (or `uv` for PyPI).
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement in a `os.MkdirTemp` dir. For npm, rewrite `package.json` to the exact version after install so that `npm ci` accepts it; verify with a real `npm ci --dry-run` in Step 4.
- [ ] **Step 4:** Run the tests. Then do one manual real run with `npm` from the host into a temp dir: `go run ./cmd/hac lock` in a scratch repo with `package: npm:@modelcontextprotocol/server-everything@*`. Check that `npm ci --ignore-scripts` in `harness/locks/mcp-everything` succeeds.
- [ ] **Step 5:** Commit: `feat(lock): resolve npm and PyPI MCP packages with the host's npm and uv`.

### Task 6: Relay mode of mcp-bridge

**Files:**
- Create: `internal/mcpbridge/relay.go`, `internal/mcpbridge/relay_test.go`
- Modify: `internal/cli/incontainer.go` (`mcp-bridge` flags)

**Interfaces:**
- Produces:
  - `func NewRelay(cfg RelayConfig) (http.Handler, error)`;
  - `RelayConfig{Upstream string; Headers map[string]string; Secrets map[string]string; Transport http.RoundTripper}`.
    - `Headers` values may hold `${NAME}`.
    - `Secrets` comes from `SecretsEnv` turned into a map.
    - A nil `Transport` means `http.ProxyFromEnvironment` with the default TLS config.
  - It serves `/mcp` (proxied to the upstream URL, keeping the query and the path suffix) and `/healthz`.
  - CLI: `hac mcp-bridge --upstream <url> --header 'Name=value template' [--header …]`, used instead of `-- <command>`.

- [ ] **Step 1: Write failing tests** (with `httptest` upstream):
  - `TestRelayAddsHeader`: `Authorization: Bearer ${T}` with secret `T=abc`. The upstream sees `Bearer abc`, and the incoming agent request header `Authorization: Bearer evil` is replaced.
  - `TestRelayStreamsSSE`: the upstream writes two SSE events with flushes, and the client reads the first before the upstream finishes (`FlushInterval: -1`).
  - `TestRelayNoCrossHostRedirect`: a 307 from the upstream to another host is returned to the client as is, not followed.
  - `TestRelayMissingSecret`: `${T}` without the secret → `NewRelay` returns an error naming `T`.
  - `TestRelaySessionHeader`: `Mcp-Session-Id` passes both ways.
- [ ] **Step 2:** Run `GOTOOLCHAIN=local go test ./internal/mcpbridge/ -run Relay`. Expected: FAIL.
- [ ] **Step 3:** Implement with `httputil.ReverseProxy` (`Rewrite`, `SetURL`, then set headers; `Host` set to the upstream). Expand `${NAME}` only from `Secrets`.
- [ ] **Step 4:** Run the tests and the full suite. Expected: PASS.
- [ ] **Step 5:** Commit: `feat(mcpbridge): relay remote MCP servers and add headers from secrets`.

### Task 7: Sandbox build for package and url MCPs

**Files:**
- Modify:
  - `internal/sandbox/components.go` (agent egress for OAuth, relay egress), `internal/sandbox/dockerfile.go`, `internal/sandbox/compose.go` (`MCPService`, env, auth volume), `internal/sandbox/images.go`;
  - `internal/cli/sandbox.go` (`prepare`), `build/runtime.Dockerfile` if needed;
  - golden testdata.
- Create: `internal/sandbox/mcpkinds_test.go`

**Interfaces:**
- Consumes: Tasks 2, 4, 6; Task 1 facts.
- Produces:
  - `MCPImage` gains:
    - `Kind string`;
    - `Package spec.Package`;
    - `Version string` (pinned or exact);
    - `Locked bool`;
    - `Bin string`;
    - `Args []string`;
    - `Upstream string`;
    - `Headers map[string]string`.
  - `MCPService` gains `Env map[string]string`.
  - `const UVImage = "ghcr.io/astral-sh/uv:python3.12-bookworm-slim@sha256:<digest resolved at implementation>"`.
  - `func OAuthMCPs(e spec.Harness) []string` (sorted names with `auth: oauth`).
  - `Inputs.OAuth bool`: mount each agent's login volume even for key methods (profile `auth.DefaultProfile`).

Rulings already taken by this plan:
- **npm package images** build `FROM` the agent base (`DefaultBase` or `runtime.base`), not a separate node image. The base is already pinned, has node, and in the cloud e2e carries the build proxy CA. Teams also control Node this way.
- **PyPI images** build `FROM UVImage`.
- **The relay image** is `FROM scratch` with `/hac/hac` from the runtime image and `/etc/ssl/certs/ca-certificates.crt` copied from `EnvoyImage`. Go then finds system roots, and no new dependency is needed.

- [ ] **Step 1: Write failing tests**
  - `TestMCPDockerfileNpmLocked`:
    - contains `COPY mcp-gh/ /opt/mcp/` and `RUN cd /opt/mcp && npm ci --omit=dev`;
    - `CMD` is `["/opt/mcp/node_modules/.bin/<bin>", args…]` when `Bin` is set, else `["npx","--no-install","--prefix","/opt/mcp","<name>", args…]`.
  - `TestMCPDockerfileNpmPersonal`: `RUN mkdir -p /opt/mcp && cd /opt/mcp && npm install --omit=dev <name>@<exact>`.
  - `TestMCPDockerfilePypi`: `FROM ` + `UVImage`, `uv venv /opt/mcp/venv`, `uv pip install --python /opt/mcp/venv --require-hashes -r /opt/mcp/requirements.txt`, and `CMD ["/opt/mcp/venv/bin/<bin or name>", args…]`.
  - `TestRelayDockerfile`: `FROM scratch`, the CA bundle copied, `ENTRYPOINT` with `--upstream`, one `--header` per header, sorted, and no secret value.
  - `TestComposeMCPEnv`: `env` keys appear in the service `environment` next to the proxy variables.
  - `TestComponentsOAuth`: a team `url` MCP with `auth: oauth` adds its URL host and `network` to the agent component, and gets no `mcp-<name>` component.
  - `TestComponentsRelay`: an `auth: header` MCP gets component `mcp-<name>` whose egress is the URL host plus `network`.
  - `TestComposeOAuthVolume`: `Inputs.OAuth` with Claude `api_key` still mounts `hac-auth-claude-code-default` at the volume dir.
  - Image and command MCPs with `args` append them to the command.
  - Goldens: add one MCP of each new kind to the compose golden case.
- [ ] **Step 2:** Run `GOTOOLCHAIN=local go test ./internal/sandbox/`. Expected: FAIL.
- [ ] **Step 3:** Implement. In `prepare`:
  - copy the lockfiles from the host repo into `.hac/build/mcp-<name>/` via `pr.gen`;
  - skip OAuth MCPs (no service);
  - resolve the digest of `UVImage` once with `docker buildx imagetools inspect` and put it in the constant.
  - In the agent Dockerfile, add the Codex MCP credentials symlink into the login volume, using the path from Task 1.
- [ ] **Step 4:** Run the tests (`-update` only for goldens whose diff you read). Then run the full suite. Expected: PASS.
- [ ] **Step 5:** Commit: `feat(sandbox): build package MCPs, relay url MCPs, OAuth volume`.

### Task 8: Render and plan

**Files:**
- Modify: `internal/render/claudecode/render.go`, `internal/render/codex/render.go`, `internal/plan/snapshot.go`, goldens
- Create: `internal/render/claudecode/remote_test.go`, `internal/render/codex/remote_test.go`

**Interfaces:**
- Consumes: Task 1 facts, `spec.MCP.Kind`.
- Produces: the snapshot keys:
  - `MCP[name]` = `image <ref>`, `command <path>`, `package <pkg> (<version>)` or `url <url> auth=<auth>`;
  - `Egress["agent:mcp:<name>"]` lists the OAuth hosts.

- [ ] **Step 1: Write failing tests**
  - Claude: an OAuth MCP renders `{"type":"http","url":"https://mcp.linear.app/mcp"}`, and a header MCP renders `render.MCPURL(name)`.
  - Codex: an OAuth MCP's `config.toml`/`managed_config.toml` server has `url = 'https://mcp.linear.app/mcp'`. `requirements.toml` identity is that URL. The managed config sets the OAuth store key from Task 1 to the file value.
  - `plan` text for a package MCP shows the pinned version, and for an OAuth MCP shows the line `egress агента: mcp.linear.app (mcp:linear)` in the format of the existing egress lines.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement. `plan.Snapshot` needs the lock for package versions; pass it the way agents' versions are passed now.
- [ ] **Step 4:** Run the tests and the full suite. Expected: PASS.
- [ ] **Step 5:** Commit: `feat(render): remote OAuth MCPs for Claude Code and Codex; plan shows MCP kinds`.

### Task 9: `hac mcp login` and `hac egress suggest`

**Files:**
- Create: `internal/cli/mcp.go`, `internal/cli/mcp_test.go`, `internal/cli/egress.go`, `internal/cli/egress_test.go`, `internal/cli/testdata/proxylogs/*.jsonl`
- Modify: `internal/cli/cli.go` (register), `internal/audit/event.go` (`MCPLogin = "mcp.login"`), `internal/cli/auth.go` (status lists OAuth MCPs)

**Interfaces:**
- Consumes: `sandbox.OAuthMCPs`, `mcpcatalog`, and the proxy log layout `<repo>/.hac/logs/proxy/egress-<service>.jsonl` with fields `service`, `authority` and `code`.
- Produces:
  - `hac mcp login <agent> <name>`;
  - `hac egress suggest [--since <dur|time>] [--write]`;
  - `func suggestEgress(logs []proxyLine, e spec.Harness) []Suggestion` with `Suggestion{Target string /* "mcp.<name>.network" | "network.egress" */; Host string; Known string /* catalog key or "" */}`;
  - `func applySuggestions(yamlDoc []byte, s []Suggestion) ([]byte, error)`.

- [ ] **Step 1: Write failing tests**
  - `TestMCPLoginArgs`: with a running fake Docker, `mcp login claude-code linear` runs `exec -it --user agent agent <realBin(claude-code)> mcp login linear --no-browser`; for codex, `… mcp login linear --no-browser`.
  - `TestMCPLoginRejects`: a non-OAuth MCP name → `linear is not a remote OAuth MCP server (auth: oauth)`; unknown agent → error; sandbox not running → `run hac up first`.
  - `TestMCPLoginAudit`: event `mcp.login` with `hac.agent`, `hac.mcp`, `hac.ok`.
  - `TestSuggestEgress`, over fixture logs:
    - a 403 for `mcp-gh` `api.github.com:443` → `{mcp.gh.network, api.github.com, npm:@modelcontextprotocol/server-github}`;
    - a 200 → no suggestion;
    - a 403 for `agent` → `network.egress`;
    - port 443 printed without port, other ports kept (`db.test:5432`);
    - duplicates collapsed;
    - a malformed line skipped and counted;
    - a service with no matching MCP → skipped, with a note.
  - `TestApplySuggestions`: adds to an existing `network:` sequence, creates `network:` under an MCP that has none, keeps comments, and is idempotent (applying twice gives the same bytes).
  - `TestAuthStatusListsOAuth`: `hac auth status` prints `remote MCP linear (oauth): sign in with hac mcp login <agent> linear`.
- [ ] **Step 2:** Run `GOTOOLCHAIN=local go test ./internal/cli/ -run 'MCPLogin|Suggest|ApplySuggestions|AuthStatusListsOAuth'`. Expected: FAIL.
- [ ] **Step 3:** Implement, reusing `parseSince` from `logs.go`. The output ends with `review the change, then commit it; hac never opens egress by itself`.
- [ ] **Step 4:** Run the tests and the full suite. Expected: PASS.
- [ ] **Step 5:** Commit: `feat(cli): hac mcp login and hac egress suggest`.

### Task 10: e2e, docs

**Files:**
- Create: `e2e/z_mcpkinds_test.go`, `e2e/testdata/relay-upstream/` (if needed)
- Modify: `e2e/sandbox_test.go` (fixture harness), `README.md`, the spec §11 «Реализация» (new section in `2026-12-07-hac-import-design.md`)

- [ ] **Step 1: Write the e2e tests** (numbered after the existing ones):
  - **npm package MCP:** the fixture adds `pkg: { package: "npm:@modelcontextprotocol/server-everything@<current major>", network: [] }`, and `hac lock` creates `harness/locks/mcp-pkg/`. After `up`, an MCP `tools/list` through `http://mcp-pkg:8080/mcp` from the agent container returns tools.
  - **Header relay:** a test HTTP MCP upstream runs as an extra compose-network container or in `allowed.test` (reuse how `allowed.test` is served today). `relay: { url: https://allowed.test/mcp, auth: header, headers: { X-Token: "${ECHO_TOKEN}" }, secrets: [ECHO_TOKEN] }`. The upstream sees `X-Token`, and `env`/`docker inspect` of the agent container does not contain the token value. If the upstream needs TLS the fixture cannot provide, say so in a ledger ruling and test the relay over the compose network with an `http` upstream through a test-only flag, never by weakening the https rule.
  - **Egress suggest:** a curl from the `pkg` MCP container to `denied.test` → `hac egress suggest` prints `mcp.pkg.network: denied.test`.
- [ ] **Step 2:** Run e2e (command in Global Constraints). Expected: the earlier tests plus the new ones pass; the registry check skips as before.
- [ ] **Step 3:** README: in the section on MCP, the four kinds with one example each, `hac mcp login`, `hac egress suggest`, and that `hac lock` needs `npm`/`uv` on the host for package MCPs. Manual acceptance list:
  - a real OAuth MCP via `hac mcp login` in Claude and Codex, which survives `hac down`/`up`;
  - every `UNVERIFIED` line from Task 1.
- [ ] **Step 4:** Spec §11: what was implemented, every ruling of this plan, and the verified facts from Task 1.
- [ ] **Step 5:** Run the full unit suite. Commit: `test(e2e): package and relay MCPs, egress suggest; docs`.
