# Change requests and audit log

## Change requests

An agent cannot change the harness. When it needs a new permission, network access, MCP server, skill or instruction change, it calls the `request_change` tool of the built-in `harness` MCP server. The rule to do so is the first line of both agents' instructions, and proxy and path-guard denials point to the tool.

A request must contain the full new content of the changed files, the reason, the alternatives the agent tried, a checklist (is it necessary; temporary or permanent; effect on permissions, network, secrets and context; risks; how to verify) and the layer. The server rejects incomplete requests with a list of what is missing; requests for the personal layer are checked against the policy right away.

```sh
hac requests                      # pending requests (--all for all, --json)
hac requests show <id>            # the request, its file diff and the plan after applying it
hac requests apply <id>           # team layer: branch harness/req-<id>; personal: harness.local.yaml
hac requests reject <id> --reason "use the mock instead"
```

- **Team layer.** `apply` creates a commit on branch `harness/req-<id>` from the current `HEAD`, with the request in the commit message, without touching the working copy, the index or the current branch. Then: `git switch harness/req-<id> && hac lock && hac plan`, push, open a pull request.
- **Personal layer.** `apply` shows the full diff and plan, checks the policy and asks for confirmation (`--yes` without a terminal). Requests that change secret sources or add a personal MCP server with network or secrets also need `--allow-sensitive`: the policy allows it, but the agent asked for it.
- **Untrusted input.** The host re-validates the request file, re-checks paths (only `harness.yaml`, `harness/` and agent configs and instructions; never `harness.lock`, `.hac/` or `.git/`), escapes agent text before printing, and runs git without hooks or fsmonitor, with git directories computed on the host.
- The agent learns the decision through `request_status`. `hac up` and `hac run` remind you of pending requests.

Requests are stored in `.hac/requests/`, written only by the `mcp-harness` service; the agent's clone has no `.hac/`.

## Audit log

Every session writes events to `.hac/logs/` as OpenTelemetry log records (JSONL): session start and end with the hashes of `harness.lock` and the personal layer and the agent version, tool calls, path-guard and proxy denials, requests and decisions, and `HAC_ALLOW_HOST` overrides.

```sh
hac logs                          # everything, by time
hac logs --event proxy.denied     # only proxy denials (--event may repeat)
hac logs --session <id> --since 2h
hac logs --json                   # raw OTel lines
```

If the journal is unavailable, the agent keeps working (the hook prints one line, `hac: audit unavailable`) and `hac drift` shows that `mcp-harness` is not running. Each day's file is capped at 100 MiB.

Agent commits carry trailers that tie them to the harness they were made under: `Harness-Agent: <agent> <version>`, `Harness-Lock: <sha256 of harness.lock>` and, when a personal layer is present, `Harness-Local`.
