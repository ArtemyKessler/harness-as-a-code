//go:build unix

package incontainer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// AuthPaths are where sign-in lives in the agent container (agent login design §5).
type AuthPaths struct {
	Home   string // agent's home
	Volume string // login volumes: Volume/<agent>
	Run    string // key files: Run/<agent>/<auth.KeyFile>
	Real   string // real agent binaries
}

// DefaultAuthPaths are the container's paths.
var DefaultAuthPaths = AuthPaths{Home: render.AgentHome, Volume: auth.VolumeDir, Run: auth.RunDir, Real: "/usr/local/lib/hac/real"}

// CredFile is agent's credentials symlink and its target in the login volume.
func (p AuthPaths) CredFile(agent string) (link, target string) {
	h, v := auth.CredRel(agent)
	return filepath.Join(p.Home, h), filepath.Join(p.Volume, agent, v)
}

// RepairCredLink makes link a symlink to target again. An agent that saved its credentials
// by rename replaced the symlink with a file: the newer of that file and target wins.
//
// The login volume is shared with other projects whose agents may plant a symlink, directory
// or FIFO in place of target: anything but a regular file there is removed first, and target
// is never followed.
func RepairCredLink(link, target string) error {
	if tst, err := os.Lstat(target); err == nil && !tst.Mode().IsRegular() {
		if err := os.RemoveAll(target); err != nil {
			return err
		}
	}
	st, err := os.Lstat(link)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case st.Mode()&fs.ModeSymlink != 0:
		if cur, _ := os.Readlink(link); cur == target {
			return nil
		}
		if err := os.Remove(link); err != nil {
			return err
		}
	case st.Mode().IsRegular():
		tst, terr := os.Lstat(target)
		if errors.Is(terr, fs.ErrNotExist) || (terr == nil && st.ModTime().After(tst.ModTime())) {
			if err := moveInto(link, target); err != nil {
				return err
			}
		}
		if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	default:
		return fmt.Errorf("%s is neither a file nor a symlink", link)
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	return os.Symlink(target, link)
}

// moveInto copies src over dst atomically (0600): src and dst sit on different filesystems.
func moveInto(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".hac-cred-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// PrepareAuth readies agent's sign-in before it starts and returns the environment it adds.
// run executes a real agent binary with stdin (Codex API key login).
func PrepareAuth(agent string, c spec.AuthChoice, p AuthPaths, run func(name string, stdin []byte, args ...string) error) ([]string, error) {
	link, target := p.CredFile(agent)
	key := func() (string, error) {
		f := filepath.Join(p.Run, agent, auth.KeyFile(c.Method))
		b, err := os.ReadFile(f)
		v := strings.TrimSpace(string(b))
		if err != nil || v == "" {
			return "", fmt.Errorf("no key for %s (%s); run hac up", agent, c.Method)
		}
		return v, nil
	}
	switch {
	case c.Method == auth.Subscription:
		if agent == "codex" && apiKeyLogin(link) {
			// a previous API key login lives in the container layer; never move it into the volume
			if err := os.Remove(link); err != nil {
				return nil, err
			}
		}
		return nil, RepairCredLink(link, target)
	case agent == "claude-code" && c.Method == auth.SetupToken:
		v, err := key()
		if err != nil {
			return nil, err
		}
		return []string{"CLAUDE_CODE_OAUTH_TOKEN=" + v}, nil
	case agent == "claude-code" && c.Method == auth.APIKey:
		_, err := key() // apiKeyHelper reads it; fail early when it is missing
		return nil, err
	case agent == "codex" && c.Method == auth.APIKey:
		v, err := key()
		if err != nil {
			return nil, err
		}
		// no login volume is mounted: the login file goes to the container layer, not the symlink
		if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err := run(filepath.Join(p.Real, "codex"), []byte(v), "login", "--with-api-key"); err != nil {
			return nil, fmt.Errorf("codex login --with-api-key: %w", err)
		}
		return nil, nil
	}
	return nil, fmt.Errorf("%s: unsupported sign-in method %q", agent, c.Method)
}

// apiKeyLogin reports whether link is a regular Codex auth.json of an API key login
// (auth_mode "apikey"; a ChatGPT login may also carry an exchanged key and is kept).
func apiKeyLogin(link string) bool {
	st, err := os.Lstat(link)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	b, err := os.ReadFile(link)
	if err != nil {
		return false
	}
	var v struct {
		Mode string `json:"auth_mode"`
	}
	return json.Unmarshal(b, &v) == nil && v.Mode == "apikey"
}

// runQuiet runs name with stdin; its output is dropped (it may echo what it was given).
func runQuiet(name string, stdin []byte, args ...string) error {
	c := exec.Command(name, args...)
	c.Stdin = bytes.NewReader(stdin)
	if err := c.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("exit %d", exit.ExitCode())
		}
		return err
	}
	return nil
}

// AuthKey prints agent's API key for apiKeyHelper.
func AuthKey(agent, runDir string, w io.Writer) error {
	b, err := os.ReadFile(filepath.Join(runDir, agent, auth.KeyFile(auth.APIKey)))
	if err != nil {
		return fmt.Errorf("no API key for %s; run hac up", agent)
	}
	_, err = io.WriteString(w, strings.TrimSpace(string(b)))
	return err
}
