package incontainer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
)

// SyncTimeout bounds the sync hook: a slow fetch must not hold the agent (fail-open).
const SyncTimeout = 5 * time.Second

// SyncResult is what one sync of the agent's clone from the host remote found.
type SyncResult struct {
	Branch        string
	Upstream      string // "host/<branch>"
	Behind        int    // upstream commits not in HEAD
	FastForwarded bool
	Dirty         bool
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	return runGitEnv(ctx, dir, nil, args...)
}

// runGitEnv is runGit with extra environment variables.
func runGitEnv(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	if env != nil {
		c.Env = append(os.Environ(), env...)
	}
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// Sync fetches the read-only host remote and fast-forwards the current branch when the
// tree is clean and the branch is behind its host upstream; otherwise it only reports.
func Sync(ctx context.Context, dir string) (SyncResult, error) {
	var r SyncResult
	if _, err := runGit(ctx, dir, "fetch", "--quiet", "host", "--prune", "--no-recurse-submodules"); err != nil {
		return r, err
	}
	branch, err := runGit(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return r, nil // detached HEAD: nothing to follow
	}
	r.Branch = branch
	up, err := runGit(ctx, dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	if err != nil || !strings.HasPrefix(up, "host/") {
		return r, nil
	}
	r.Upstream = up
	n, err := runGit(ctx, dir, "rev-list", "--count", "HEAD.."+up)
	if err != nil {
		return r, err
	}
	r.Behind, _ = strconv.Atoi(n)
	st, err := runGit(ctx, dir, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return r, err
	}
	r.Dirty = st != ""
	if r.Behind == 0 || r.Dirty {
		return r, nil
	}
	if _, err := runGit(ctx, dir, "merge-base", "--is-ancestor", "HEAD", up); err != nil {
		return r, nil // diverged
	}
	if _, err := runGit(ctx, dir, "merge", "--ff-only", "--quiet", up); err != nil {
		return r, err
	}
	r.FastForwarded = true
	return r, nil
}

// SyncMessage is the context the agent gets about the host remote ("" when nothing is new).
func SyncMessage(r SyncResult) string {
	switch {
	case r.FastForwarded:
		return fmt.Sprintf("fast-forwarded %s to %s (%d commits)", r.Branch, r.Upstream, r.Behind)
	case r.Behind > 0:
		m := fmt.Sprintf("host has %d new commits on %s (%s); integrate them with git rebase or git merge when it fits your task",
			r.Behind, r.Branch, r.Upstream)
		if r.Dirty {
			m += " (your working tree has uncommitted changes)"
		}
		return m
	}
	return ""
}

// SyncHook is the SessionStart/UserPromptSubmit hook: it syncs the clone and tells the agent
// what changed on the host. On UserPromptSubmit it speaks only when the host upstream moved
// since the last time it spoke. It always returns 0 (fail-open).
func SyncHook(ctx context.Context, dir string, stdin io.Reader, stdout, stderr io.Writer, post func(audit.Event) error) int {
	var in struct {
		Event string `json:"hook_event_name"`
	}
	_ = json.NewDecoder(io.LimitReader(stdin, 1<<20)).Decode(&in)
	if in.Event == "" {
		in.Event = "SessionStart"
	}
	ctx, cancel := context.WithTimeout(ctx, SyncTimeout)
	defer cancel()
	r, err := Sync(ctx, dir)
	if err != nil {
		msg := strings.ReplaceAll(err.Error(), "\n", " ")
		fmt.Fprintln(stderr, "hac: sync with host failed:", msg)
		if post != nil {
			_ = post(event(audit.CloneSync, "sync with host failed", map[string]any{"hac.error": msg, "hac.session": os.Getenv("HAC_SESSION")}))
		}
		return 0
	}
	msg := SyncMessage(r)
	if msg == "" {
		return 0
	}
	if r.Upstream != "" {
		tip, _ := runGit(ctx, dir, "rev-parse", r.Upstream)
		seen, _ := runGit(ctx, dir, "rev-parse", "--git-path", "hac-sync-seen")
		if seen != "" && !strings.HasPrefix(seen, "/") {
			seen = dir + "/" + seen
		}
		if seen != "" {
			prev, _ := os.ReadFile(seen)
			if in.Event == "UserPromptSubmit" && strings.TrimSpace(string(prev)) == tip {
				return 0
			}
			_ = os.WriteFile(seen, []byte(tip+"\n"), 0o644)
		}
	}
	out := map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": in.Event, "additionalContext": msg}}
	b, _ := json.Marshal(out)
	fmt.Fprintln(stdout, string(b))
	return 0
}
