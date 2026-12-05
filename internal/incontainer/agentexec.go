//go:build unix

package incontainer

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// AgentBins maps agent keys to their CLI binary names.
var AgentBins = map[string]string{"claude-code": "claude", "codex": "codex"}

// AgentExec takes the one-agent lock (spec Q8) and execs the real agent binary in its place.
// The lock fd survives exec, so the lock lives exactly as long as the agent.
func AgentExec(lockPath, realDir, agent string, args []string) error {
	bin, ok := AgentBins[agent]
	if !ok {
		return fmt.Errorf("unknown agent %q", agent)
	}
	fd, err := unix.Open(lockPath, unix.O_RDWR|unix.O_CREAT, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", lockPath, err)
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		holder, _ := os.ReadFile(lockPath)
		f := strings.Fields(string(holder))
		who := "unknown"
		if len(f) == 2 {
			who = f[1] + " pid " + f[0]
		}
		unix.Close(fd)
		return fmt.Errorf("another agent session is running in this sandbox (%s); one agent per sandbox — use another worktree", who)
	}
	_ = unix.Ftruncate(fd, 0)
	_, _ = unix.Pwrite(fd, []byte(strconv.Itoa(os.Getpid())+" "+agent+"\n"), 0)
	env := append(os.Environ(), "HAC_SANDBOX=1")
	path := filepath.Join(realDir, bin)
	return fmt.Errorf("exec %s: %w", path, unix.Exec(path, append([]string{bin}, args...), env))
}
