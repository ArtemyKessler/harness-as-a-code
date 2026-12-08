//go:build unix

package incontainer

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
)

// AgentBins maps agent keys to their CLI binary names.
var AgentBins = map[string]string{"claude-code": "claude", "codex": "codex"}

// AgentExec takes the one-agent lock (spec Q8) and execs the real agent binary in its place.
// The lock fd survives exec, so the lock lives exactly as long as the agent. Before exec it
// names the session (HAC_SESSION, HAC_AGENT) and journals session.start through post;
// a failed post only prints one line (fail-open). post may be nil.
func AgentExec(lockPath, realDir, agent string, args []string, post func(audit.Event) error) error {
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
	var sid [8]byte
	if _, err := rand.Read(sid[:]); err != nil {
		return err
	}
	session := hex.EncodeToString(sid[:])
	env := append(os.Environ(), "HAC_SANDBOX=1", "HAC_AGENT="+agent, "HAC_SESSION="+session)
	choice, managed := auth.ParseEnv(os.Getenv(auth.Env))[agent]
	if managed {
		extra, err := PrepareAuth(agent, choice, DefaultAuthPaths, runQuiet)
		if err != nil {
			unix.Close(fd)
			return err
		}
		env = append(env, extra...)
	}
	if post != nil {
		entry := "exec"
		switch {
		case os.Getenv("SSH_CONNECTION") != "":
			entry = "ssh"
		case IsTTY(os.Stdin):
			entry = "run"
		}
		e := event(audit.SessionStart, "agent session started", map[string]any{
			"hac.agent": agent, "hac.agent_version": agentVersion(os.Getenv("HAC_AGENTS"), agent), "hac.session": session,
			"hac.lock_hash": os.Getenv("HAC_LOCK_HASH"), "hac.local_hash": os.Getenv("HAC_LOCAL_HASH"), "hac.entry": entry, "hac.auth_method": choice.Method})
		if err := post(e); err != nil {
			fmt.Fprintln(os.Stderr, "hac: audit unavailable:", err)
		}
	}
	path := filepath.Join(realDir, bin)
	return fmt.Errorf("exec %s: %w", path, unix.Exec(path, append([]string{bin}, args...), env))
}

// IsTTY reports a terminal (not /dev/null, which is also a character device).
func IsTTY(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), ioctlGetTermios)
	return err == nil
}
