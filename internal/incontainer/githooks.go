package incontainer

// GitHooksDir holds one dispatcher script per client hook in the agent image;
// the agent's git finds it through core.hooksPath in GIT_CONFIG_* (plan 4).
const GitHooksDir = "/usr/local/lib/hac/git-hooks"

// GitHookNames are the client-side hooks the dispatcher forwards.
var GitHookNames = []string{"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit", "pre-merge-commit",
	"prepare-commit-msg", "commit-msg", "post-commit", "pre-rebase", "post-checkout", "post-merge", "pre-push",
	"post-rewrite", "reference-transaction", "push-to-checkout", "pre-auto-gc"}
