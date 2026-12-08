# Clients

The agent always runs inside the sandbox. Clients attach to it.

## Terminal

```sh
hac run claude-code [-- <agent args>]   # or codex
hac shell                               # bash in the agent container
hac exec -- npm test                    # a project command in the sandbox; its exit code is passed through
```

`hac run` refuses to start when `hac drift` finds unreviewed harness changes, and fetches the agent's branches when the session ends.

## Claude Desktop and SSH clients

`hac up` starts `sshd` in the agent container and writes an SSH host entry named after the project to `~/.config/hac/ssh/config.d/<project>`. SSH goes through a relay published on `127.0.0.1`. Port and agent forwarding are disabled.

`hac` changes `~/.ssh/config` only with your consent: in a terminal, `hac up` asks once whether to add `Include ~/.config/hac/ssh/config.d/*` at the top (a "no" is remembered), and `hac up --ssh-config` adds it without asking. Without the line, connect with `ssh -F ~/.config/hac/ssh/config.d/<project> <project>`, or add the line yourself.

In Claude Desktop, add an SSH environment with that host name; Claude Code then runs remotely inside the sandbox, in the agent's clone. The harness check runs for SSH sessions too.

## IDEs

`hac up` generates `.devcontainer/hac/devcontainer.json`, which attaches to the running agent container. Open the project in VS Code or a JetBrains IDE with Dev Containers support and pick that configuration; the IDE then works in the agent's clone at `/workspace`.

## Running agents on the host

The guard hook from `hac init` stops Claude Code and Codex started directly on the host in a `hac` project. To bypass it deliberately, set `HAC_ALLOW_HOST=1`; the bypass is recorded in the journal.
