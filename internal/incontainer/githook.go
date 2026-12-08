//go:build unix

package incontainer

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func gitOut(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	return strings.TrimSpace(string(out)), err
}

// repoHooksDir is where the repository itself keeps hooks: its own core.hooksPath
// (relative to the working tree root) or <common dir>/hooks.
func repoHooksDir() (string, error) {
	common, err := gitOut("rev-parse", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("git rev-parse: %w", err)
	}
	if common, err = filepath.Abs(common); err != nil {
		return "", err
	}
	if hp, err := gitOut("config", "--file", filepath.Join(common, "config"), "--includes", "--get", "core.hooksPath"); err == nil && hp != "" {
		if strings.HasPrefix(hp, "~/") {
			home, _ := os.UserHomeDir()
			hp = filepath.Join(home, hp[2:])
		}
		if !filepath.IsAbs(hp) {
			top, err := gitOut("rev-parse", "--show-toplevel")
			if err != nil {
				return "", err
			}
			hp = filepath.Join(top, hp)
		}
		return hp, nil
	}
	return filepath.Join(common, "hooks"), nil
}

// GitHook runs the repository's own hook <name>, then, for commit-msg of an agent
// commit (HAC_AGENT set), adds the Harness-* trailers (spec §7.1.1).
func GitHook(name string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// No discoverable repository (git init and clone run reference-transaction before the
	// repository is complete, git 2.5x): there is no repository hook to run.
	dir, err := repoHooksDir()
	if err != nil && name != "reference-transaction" {
		fmt.Fprintln(stderr, "hac git-hook:", err)
		return 1
	}
	if err == nil && filepath.Clean(dir) != GitHooksDir {
		hook := filepath.Join(dir, name)
		if fi, err := os.Stat(hook); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			c := exec.Command(hook, args...)
			c.Stdin, c.Stdout, c.Stderr = stdin, stdout, stderr
			if err := c.Run(); err != nil {
				var ee *exec.ExitError
				if errors.As(err, &ee) {
					return ee.ExitCode()
				}
				fmt.Fprintln(stderr, "hac git-hook:", err)
				return 1
			}
		}
	}
	agent := os.Getenv("HAC_AGENT")
	if name != "commit-msg" || agent == "" || len(args) == 0 {
		return 0
	}
	trailers := []string{"Harness-Agent: " + strings.TrimSpace(agent+" "+agentVersion(os.Getenv("HAC_AGENTS"), agent)),
		"Harness-Lock: " + os.Getenv("HAC_LOCK_HASH")}
	if lh := os.Getenv("HAC_LOCAL_HASH"); lh != "" {
		trailers = append(trailers, "Harness-Local: "+lh)
	}
	cmd := []string{"interpret-trailers", "--in-place", "--if-exists", "replace"}
	for _, t := range trailers {
		cmd = append(cmd, "--trailer", t)
	}
	c := exec.Command("git", append(cmd, args[0])...)
	c.Stderr = stderr
	if err := c.Run(); err != nil {
		fmt.Fprintln(stderr, "hac git-hook: adding Harness trailers:", err)
		return 1
	}
	return 0
}
