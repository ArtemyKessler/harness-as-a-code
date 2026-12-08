# Services and app secrets

Project code in the sandbox does not see the host's `.env`. Instead there are three mechanisms, all declared in `harness.yaml` (team layer only):

```yaml title="harness.yaml"
services:
  db:
    image: postgres:16                 # digest pinned in harness.lock
    env: { POSTGRES_PASSWORD: "${gen.pg_admin}", POSTGRES_DB: app }
    ready: [pg_isready, -U, postgres]  # healthcheck: hac up waits for it
    data: /var/lib/postgresql/data     # named volume, survives hac down
    forward: ["5434:5432"]             # fallback: 127.0.0.1:5434 in the agent → db:5432
generated: [pg_admin, owner]
app_env:
  DATABASE_URL: postgresql://app_owner:${gen.owner}@db:5432/app
agent_env: [OPENAI_API_KEY]            # dev keys: values from harness.local.yaml
exec:
  secrets: [LEGACY_DATABASE_URL, FACEIT_API_KEY]
  network: ["host.docker.internal:5433", open.faceit.com]
```

## Sandbox services

Each service runs in its own internal network, reachable by the agent and `hac exec` but not by MCP servers; no way out, no host ports, no host mounts, minimal capabilities.

- **Generated values.** `hac up` creates the values listed in `generated` on first start and keeps them in its state directory. There are no real passwords anywhere.
- **`ready`** is a healthcheck; `hac up` waits until it passes.
- **`data`** keeps the given path in a named volume across `hac down`.
- **`forward`** is for code that hardcodes `127.0.0.1:<port>`: a forwarder in the agent and exec containers listens on that local port and connects to the service.

```sh
hac reset db              # drop the service's data and start it again
hac down --volumes        # deletes service data together with generated values
hac exec -- psql "$DATABASE_URL"   # humans reach the database through the sandbox
```

## `app_env`

The environment of project code: in the agent, in `hac exec` and in the exec container. Values are templates that may use `${gen.<name>}`; literal secrets are refused. `hac` does not create a `.env` file in the clone; dotenv libraries by default do not override variables that are already set.

## `agent_env`

Real third-party API keys for development. The team declares the names; each developer gives values in `harness.local.yaml` under `secrets` (env, file or keychain). Without a source, `hac up` fails.

!!! warning
    The agent sees these values and could send them to hosts in its egress allowlist. Use only dev accounts with no production access that you can revoke. `hac plan` warns about `agent_env`, and the journal records the names.

## `hac exec --secrets`

```sh
hac exec --secrets LEGACY_DATABASE_URL [--yes] -- app migrate --from-legacy
```

Runs one command with real secrets (a migration from a legacy database, a production API) in a separate one-shot container over the agent's clone. The agent never has these secrets.

- Secrets are named on every run and only from `exec.secrets`. Values go through the environment of the docker process, never through arguments or files.
- The container has its own egress: the agent's plus `exec.network`. `host.docker.internal:<port>` reaches the developer's machine (on Linux the host service must listen on the docker bridge address, not only `127.0.0.1`).
- Before running, `hac` fetches the agent's branches. If the clone has commits that are not on host branches, or uncommitted changes, it asks for confirmation (`--yes` without a terminal), because you are about to run agent-written code with real secrets. The container runs the same harness check as an agent start, and the agent container is paused for the duration.
- Ignored files of the clone and code in shared volumes (`node_modules`, `.venv`) are not covered by that check.
