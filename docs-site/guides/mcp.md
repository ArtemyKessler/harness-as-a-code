# MCP servers

Every MCP server runs in its own container with its own network allowlist and its own secrets. Each server has exactly one source: `image`, `command`, `package` or `url`.

```yaml title="harness.yaml"
mcp:
  db:     { image: ghcr.io/acme/db-mcp@sha256:…, secrets: [DB_URL], network: ["db.internal:5432"] }
  tools:  { command: ./harness/tools/tools-mcp, mounts: ["workspace:ro"] }
  github: { package: "npm:@modelcontextprotocol/server-github@2", args: [--toolsets, repos],
            env: { GITHUB_HOST: github.com }, secrets: [GITHUB_TOKEN], network: [api.github.com] }
  fetch:  { package: "pypi:mcp-server-fetch>=2025.1", bin: mcp-server-fetch, network: ["*.example.org"] }
  sentry: { url: https://mcp.sentry.dev/mcp, auth: header,
            headers: { Authorization: "Bearer ${SENTRY_TOKEN}" }, secrets: [SENTRY_TOKEN] }
  linear: { url: https://mcp.linear.app/mcp, auth: oauth }
```

The agents reach every server at `http://mcp-<name>:8080/mcp`. The name `harness` is reserved for the built-in server.

## Sources

### `image`

A container image that serves MCP. `hac lock` pins its digest.

### `command`

A stdio server from the repository, under `harness/tools/`. It runs in an image built on the agent's base image, behind `hac mcp-bridge`, which serves it over streamable HTTP. The script runs from a read-only copy of the host repository, never from the agent's clone. `mounts: ["workspace:ro"]` gives it the clone read-only.

### `package`

An npm package (`npm:<name>@<semver range>`) or a PyPI package (`pypi:<name><PEP 440 specifier>`).

- `hac lock` pins the exact version and the whole dependency tree into `harness/locks/mcp-<name>/` (`package.json` + `package-lock.json`, or `requirements.txt` with hashes) and their hashes into `harness.lock`. Commit these files.
- The image is built from the lock files (`npm ci`, `uv pip install --require-hashes`), so `hac lock` needs `npm` or `uv` on the host.
- In the personal layer only exact versions are allowed (`@1.2.3`, `==1.2.3`).
- `args` and `env` are passed to the server as they are. `$` in `env` is refused: pass host values through `secrets`. `bin` selects the package's executable when it differs from the package name.

### `url`

A remote MCP server over https.

- **`auth: none`** (default) or **`auth: header`**: the agent talks to a local relay `mcp-<name>`, and the relay goes out through its own Envoy (the host of `url` is already in its egress) and adds the headers, only for paths under the path of `url`. `Authorization`, `Cookie` and `*-Token`/`*-Key`/`*-Secret` headers must take their value from a secret; `${NAME}` is filled from this server's secret, so the agent never sees the token. Credentials in the URL are refused.
- **`auth: oauth`**: the server is given to the agents directly, its host is added to the agent's egress (so only in `harness.yaml`), and the agent itself signs in:

  ```sh
  hac mcp login claude-code linear   # prints a sign-in link; the token is stored in the agent's login volume
  hac auth status                    # also lists remote MCP servers still waiting for sign-in
  ```

  The token survives `hac down`/`hac up`. Like a subscription login, it is readable by the agent and project code.

## Secrets

The team layer names the secrets a server needs; each developer gives them a source in the personal layer:

```yaml title="harness.local.yaml"
secrets:
  GITHUB_TOKEN: { env: GITHUB_TOKEN }
  SENTRY_TOKEN: { keychain: { service: sentry, account: work } }   # macOS security / Linux secret-tool
  DB_URL:       { file: ~/.config/acme/db-url }
```

Values are read on the host at `hac up` and delivered as files in `/run/hac/secrets` of that server's container only.

## Network

A server has no network until it declares `network`. Entries are hostnames, wildcards (`*.example.org`) or `host:port` for raw TCP.

For known servers, `hac plan` warns when `network` is missing and suggests hosts from a built-in catalog. To see what the proxy has denied:

```sh
hac egress suggest [--since 24h] [--write]
```

It reads denials from `.hac/logs/proxy/` and proposes `mcp.<name>.network: <host>` lines (or `network.egress` for the agent). With `--write` it appends them: to `harness.yaml` for team servers, to `harness.local.yaml` for personal ones. Review and commit the change like any other harness change.

## Personal MCP servers

`harness.local.yaml` may add its own servers. They may declare their own network (shown as a warning in `plan`) and may only mount `workspace:ro`. A personal server cannot take a name the team layer uses and cannot get secrets the team layer has not declared.
