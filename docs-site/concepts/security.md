# Security model

The sandbox is the security boundary. Agent permissions (`permissions.allow`/`deny`) shape the agent's behavior, but `hac` does not rely on them for security: a determined or confused agent can run anything inside its container. What it cannot do is reach beyond the container.

## What the sandbox enforces

**Network closed by default.** The agent and every MCP server sit on internal Docker networks with no route out. Each has its own Envoy proxy that allows only its declared destinations (`network.egress` for the agent, `mcp.<name>.network` per MCP server). Everything else gets a 403 that names the destination and the service; `hac egress suggest` turns recent denials into proposed declaration lines, which a human reviews. `hac` never opens the network on its own.

**Package registries read-only.** For hosts in `network.registries`, Envoy terminates TLS with the sandbox CA and passes only `GET` and `HEAD`, so the agent can install packages but cannot publish. The CA is created on the host; its key never enters a container.

**Secrets only where needed.** An MCP server's secrets are files in `/run/hac/secrets` of that server's container only. The agent does not have them, and they do not appear in the compose file or `docker inspect`. Remote MCP servers with header auth get their token added by a relay, so the agent never sees it.

**No path to the host's git.** The agent works in its own clone in a Docker volume. The host's `.git` is visible only read-only. The agent therefore cannot plant a git hook, a config or a file that the host's git (or an IDE) later executes. Agent commits enter the host only via `hac fetch`, as bundles verified in quarantine, into `refs/remotes/agent/*`.

**Harness read-only for the agent.** The harness in the clone, including the files of git hook managers (`.husky/`, `.githooks/`, `.lefthook/`, `lefthook.yml`, `.pre-commit-config.yaml`), is checked against the host's history before every agent start; scripts run from a read-only host copy. Changes go through [change requests](../guides/requests.md) and human review.

**Hook files flagged on the way in.** An agent can still commit a change to a hook file in its session; `hac fetch` then names every such file per branch (and files under the host's `core.hooksPath` when it lies in the working tree) before you merge or check out the branch, because the host's git would run them.

**Wildcards stay narrow.** A wildcard destination over a public suffix (`*.com`, `*.co.uk`, `*.github.io`, `*.ngrok.io`) is refused: anyone can register a domain under it.

**No host ports, no host mounts for services.** Service containers (databases) live on their own internal network, with dropped capabilities and no published ports.

**Humans push.** The agent commits; a human pushes from the host after review.

## Residual risks

These are known and accepted in the MVP:

- **Credentials the agent needs are readable by the agent.** A subscription token, an API key used by the agent itself, `agent_env` values and remote MCP OAuth tokens live inside the agent container. The agent or any project code can read them and send them to hosts in the agent's egress allowlist. Use dev accounts you can revoke. Injecting agent keys at the proxy is planned.
- **Project code runs in the sandbox.** Code the agent writes runs with the agent's network access. `hac exec` runs project commands in the sandbox; running untrusted agent code on the host (outside `hac exec` or the devcontainer) is a convention you must keep, not something `hac` can enforce.
- **Shared volumes.** Ignored files of the clone and code in shared dependency volumes (`node_modules`, `.venv`) are not covered by the `hac exec --secrets` gate.
- **MCP-to-agent connections.** An MCP server can open connections to the agent container's ports over their link network.
- **MCP images run with your UID.** Images that need their own user or home directory may not work.
- **Background processes** started by an agent can outlive the harness check that ran at agent start (time-of-check/time-of-use).

## Audit

Every session writes events to `.hac/logs/` as OpenTelemetry log records (JSONL): session start and end with the hashes of `harness.lock` and the personal layer and the agent version, tool calls, path-guard and proxy denials, change requests and decisions, and `HAC_ALLOW_HOST` overrides. See [Change requests and audit log](../guides/requests.md#audit-log).
