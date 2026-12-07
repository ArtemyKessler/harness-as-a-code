# Remote MCP OAuth: agent facts (checked 2026-12-07)

Codex CLI 0.174.0 (npm @openai/codex):
- `codex mcp login [--no-browser] [--scopes ..] <NAME>`: "Print the authorization URL and accept the callback URL without opening a browser" (`--help`).
- Config key `mcp_oauth_credentials_store`, values `auto` | `file` | `keyring` (error message for an unknown value; default `auto` in the binary's default config).
- File store: `$CODEX_HOME/.credentials.json` (binary strings: `.credentials.json` next to `MCP_OAUTH`, `file-store.lock`). Separate from `auth.json` (agent login).
- Streamable HTTP server keys: `url`, `bearer_token_env_var`, `http_headers`, `env_http_headers` (developers.openai.com MCP docs).

Claude Code 2.1.337 (npm @anthropic-ai/claude-code):
- `claude mcp login [--no-browser] <name>`: "Authenticate with an MCP server (HTTP, SSE, or claude.ai connector) … paste the redirect URL back when prompted" (`--help`).
- OAuth tokens are kept under key `mcpOAuth` of the secure storage, which on Linux is `~/.claude/.credentials.json` (binary strings: `mcpOAuth` and `storePath: …".credentials.json"`). The same file hac already links into the login volume (plan 5a).
- managed-mcp.json HTTP server: `{"type":"http","url":"…"}` (code.claude.com MCP docs; `url` without `type` is an error).

UNVERIFIED (manual acceptance):
- Claude stores the token for a server declared only in `managed-mcp.json` under `mcpOAuth` and reuses it after container recreation.
- Codex writes `.credentials.json` through the symlink into the login volume (it did so for `auth.json`, plan 5a).
