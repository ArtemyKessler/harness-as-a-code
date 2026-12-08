//go:build unix

package incontainer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// SecretExec runs one command of hac exec --secrets in the exec container: the same harness
// check as an agent session first (exit 3 on harness files the human never accepted), then the
// port forwards, then the command with the container's environment; it returns the command's
// exit code (dev services design §5).
func SecretExec(ctx context.Context, ws, hostRepo string, skip []string, forwards string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "hac secret-exec: no command")
		return 2
	}
	bad, err := CheckClone(ctx, ws, hostRepo, skip)
	if err != nil {
		fmt.Fprintf(stderr, "hac secret-exec: harness check: %v\n", err)
		return 3
	}
	if len(bad) > 0 {
		fmt.Fprintln(stderr, "hac secret-exec: harness files in the agent's clone were never accepted; the command did not run:")
		for _, p := range bad {
			fmt.Fprintln(stderr, "  "+p)
		}
		return 3
	}
	rules, err := ParseForwards(forwards)
	if err != nil {
		fmt.Fprintln(stderr, "hac secret-exec:", err)
		return 2
	}
	fctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := StartForwards(fctx, rules, stderr); err != nil {
		fmt.Fprintln(stderr, "hac secret-exec:", err)
		return 2
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = ws, os.Stdin, stdout, stderr
	err = cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.ExitCode()
	default:
		fmt.Fprintf(stderr, "hac secret-exec: %v\n", err)
		return 127
	}
}
