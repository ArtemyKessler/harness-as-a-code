package render

// ProtectedPaths are repository paths the agent must not change (spec §7.1, Q1, Q9).
var ProtectedPaths = []string{
	"harness.yaml",
	"harness.lock",
	"harness.local.yaml",
	"harness/**",
	".hac/**",
	".git/hooks/**",
	".git/config",
	"**/.claude/**",
	"**/.codex/**",
	"**/.mcp.json",
	"**/CLAUDE.md",
	"**/AGENTS.md",
	"**/.agents/**",
	"**/.devcontainer/**",
	"**/.devcontainer.json",
	"**/.vscode/**",
	// git hook managers: the host's git runs these on commit, merge and checkout
	"**/.husky/**",
	"**/.githooks/**",
	"**/.lefthook/**",
	"**/lefthook.yml",
	"**/lefthook-local.yml",
	"**/.lefthook.yml",
	"**/.lefthook-local.yml",
	"**/.pre-commit-config.yaml",
}
