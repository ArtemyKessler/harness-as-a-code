package basectx

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// git runs git in the repository without hooks, fsmonitor or line-ending conversion.
// A non-zero exit returns an error wrapping *exec.ExitError.
func (c *Context) git(stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", c.Repo, "-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false", "-c", "core.quotePath=false"}, args...)...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}
