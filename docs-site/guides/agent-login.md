# Agent sign-in

Each developer picks how each agent signs in, in the personal layer. The team may restrict the methods and pin the organization.

```yaml title="harness.local.yaml"
auth:
  claude-code: { method: subscription, profile: work }   # subscription | setup_token | api_key
  codex:       { method: api_key, secret: OPENAI_KEY }    # subscription | api_key
secrets:
  OPENAI_KEY: { keychain: { service: openai, account: work } }   # or env: / file:
```

```yaml title="harness.yaml"
auth_policy:
  claude-code: { methods: [subscription, setup_token], org: <organization uuid> }
  codex:       { methods: [subscription], workspace: <workspace id> }
```

Without an `auth` entry, an agent uses its subscription with profile `default`.

```sh
hac login claude-code             # the agent's own sign-in inside the sandbox (Claude: link + code, Codex: device code)
hac auth status                   # method, source, signed in or not, and until when
hac logout codex [--profile work] # sign out and delete the login volume (stop sandboxes using it first)
```

## Subscription

The login is kept in the Docker volume `hac-auth-<agent>-<profile>`. It is shared by every project using that profile, survives `hac down` and `hac down --volumes`, and tokens refresh themselves. Inside the container only the credentials file links into the volume (`~/.claude/.credentials.json`, `~/.codex/auth.json`). Use different profiles for different accounts or organizations.

For Codex, device-code sign-in must be enabled in the ChatGPT security settings.

## API key and `claude setup-token`

The value is read on the host at `hac up` from an env variable, a file or the system keychain (`security` on macOS, `secret-tool` on Linux) and delivered as a file in `/run/hac/auth` of the agent container only. It is not in the compose file, in `docker inspect`, in MCP containers or in `hac exec`/`hac shell` environments. Claude Code reads the key through `apiKeyHelper` and the long-lived token through `CLAUDE_CODE_OAUTH_TOKEN`; Codex signs in with the key at session start.

## Network

`hac` adds the sign-in hosts of the chosen method to the agent's egress (for example `claude.ai` and `platform.claude.com` for a Claude subscription, `auth.openai.com` and `chatgpt.com` for a Codex subscription) and shows them in `plan`. Hosts of methods you did not choose stay closed.

## Policy

`plan` fails when a method is not allowed by `auth_policy`, when a key method has no `secret`, or when a Claude API key is combined with a pinned organization (Claude would not accept it). When a profile is signed in to a different organization, `hac up` and `hac auth status` warn.

!!! note "Residual risk"
    A key or token inside the sandbox can be read by the agent and by project code, and sent to the hosts the agent may reach. Key injection at the proxy is planned.
