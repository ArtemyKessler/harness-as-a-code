package cli

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
)

// execWithSecrets runs one command with real secrets in the exec container (dev services
// design §5): only names from exec.secrets, values from the personal sources passed through
// the docker process environment, after the clone gate.
func execWithSecrets(ctx context.Context, dir string, d Deps, names []string, yes bool, args []string, stdout, stderr io.Writer) error {
	r, _, _, err := resolve(dir)
	if err != nil {
		return err
	}
	p, err := pathsFor(dir, d)
	if err != nil {
		return err
	}
	e := r.Effective
	var env []string
	for _, n := range names {
		if !slices.Contains(e.Exec.Secrets, n) {
			return fmt.Errorf("secret %s is not in exec.secrets of harness.yaml", n)
		}
		src, ok := e.Secrets[n]
		if !ok || (src.Env == "" && src.File == "" && src.Keychain == nil) {
			return violation(stdout, "secrets.missing", "exec.secrets",
				fmt.Sprintf("%s has no source: add secrets: {%s: {env: %s}} (or file/keychain) to harness.local.yaml", n, n, n))
		}
		v, err := resolveSecret(ctx, d, n, src)
		if err != nil {
			return err
		}
		if v == "" {
			return violation(stdout, "secrets.missing", "exec.secrets", fmt.Sprintf("%s is empty", n))
		}
		env = append(env, n+"="+v)
	}

	// the gate: what the human has not seen runs with real secrets only on a clear yes
	// hac's own messages go to stderr: stdout belongs to the command (hac exec --secrets ... > file)
	autoFetch(ctx, dir, d, stderr, stderr)
	running := agentRunning(ctx, d, p)
	why, err := unsavedWork(ctx, d, p, running, e.Volumes)
	if err != nil {
		return fmt.Errorf("check the agent's clone: %w", err)
	}
	out, err := d.Docker.Output(ctx, inClone(p, d, running, "rev-list", "--count", "HEAD", "--not", "--remotes=host")...)
	if err != nil {
		return fmt.Errorf("check the agent's clone: %w", err)
	}
	if n, _ := strconv.Atoi(string(bytes.TrimSpace(out))); n > 0 {
		why = append(why, fmt.Sprintf("%d commit(s) in the agent's clone that are not on any host branch", n))
	}
	if len(why) > 0 {
		fmt.Fprintln(stderr, "the command would run with real secrets over code you may not have reviewed:")
		for _, w := range why {
			fmt.Fprintln(stderr, "  "+w)
		}
		switch {
		case yes:
		case d.TTY:
			fmt.Fprint(stderr, "run with real secrets anyway? [y/N] ")
			line, _ := bufio.NewReader(d.Stdin).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
				return exitError{1}
			}
		default:
			fmt.Fprintln(stderr, "review it (hac fetch, then git log agent/<branch>) or run with --yes")
			return exitError{1}
		}
	}

	// the agent must not change the clone or read what the command writes while real secrets run
	if running {
		if err := d.Docker.Run(ctx, docker.IO{Stdout: stderr, Stderr: stderr}, docker.Compose(p.project, p.compose, "pause", "agent")...); err != nil {
			return fmt.Errorf("pause the agent: %w", err)
		}
		defer func() {
			if err := d.Docker.Run(context.WithoutCancel(ctx), docker.IO{Stdout: stderr, Stderr: stderr}, docker.Compose(p.project, p.compose, "unpause", "agent")...); err != nil {
				fmt.Fprintf(stderr, "warning: could not unpause the agent: %v; run docker compose unpause agent\n", err)
			}
		}()
	}
	tty := "-T"
	if d.TTY {
		tty = "-it"
	}
	run := []string{"run", "--rm", tty}
	for _, n := range names {
		run = append(run, "-e", n) // value from the docker process environment, never argv
	}
	run = append(append(run, sandbox.ExecService), args...)
	err = d.Docker.Run(ctx, docker.IO{Stdin: d.Stdin, Stdout: stdout, Stderr: stderr, Env: env}, docker.Compose(p.project, p.compose, run...)...)
	code := exitCodeOf(err)
	_ = hostEvent(dir, d, "exec.secrets", "command run with real secrets",
		map[string]any{"hac.secrets": strings.Join(names, ","), "hac.command": args[0], "hac.exit_code": code})
	if code != 0 {
		return exitError{code}
	}
	return err
}
