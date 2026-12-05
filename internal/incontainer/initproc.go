// Package incontainer holds the hac commands that run inside sandbox containers.
package incontainer

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// Probe checks an http:// URL (2xx) or a tcp://host:port endpoint within 2 seconds.
func Probe(target string) error {
	switch {
	case strings.HasPrefix(target, "http://"):
		c := http.Client{Timeout: 2 * time.Second}
		resp, err := c.Get(target)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("%s: status %d", target, resp.StatusCode)
		}
		return nil
	case strings.HasPrefix(target, "tcp://"):
		conn, err := net.DialTimeout("tcp", strings.TrimPrefix(target, "tcp://"), 2*time.Second)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	return fmt.Errorf("probe target must start with http:// or tcp://")
}

const hostKey = "/var/lib/hac-ssh/ssh_host_ed25519_key"

// CACert is where the sandbox CA is mounted in the agent container.
const CACert = "/usr/local/share/ca-certificates/hac-sandbox.crt"

// InitCommands lists what sandbox-init runs as root before starting sshd.
func InitCommands(caPresent bool) [][]string {
	var cmds [][]string
	if caPresent {
		cmds = append(cmds, []string{"update-ca-certificates"})
	}
	return append(cmds,
		[]string{"sh", "-c", "mkdir -p /run/hac /run/sshd && touch /run/hac/agent.lock && chown agent /run/hac/agent.lock && chmod 0644 /run/hac/agent.lock"},
		[]string{"sh", "-c", "test -f " + hostKey + " || ssh-keygen -q -t ed25519 -N '' -f " + hostKey},
	)
}

// SandboxInit prepares the agent container and runs sshd until SIGTERM.
func SandboxInit(stdout, stderr io.Writer) error {
	_, err := os.Stat(CACert)
	for _, c := range InitCommands(err == nil) {
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stdout, cmd.Stderr = stdout, stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", strings.Join(c, " "), err)
		}
	}
	sshd := exec.Command("/usr/sbin/sshd", "-D", "-e")
	sshd.Stdout, sshd.Stderr = stdout, stderr
	if err := sshd.Start(); err != nil {
		return fmt.Errorf("sshd: %w", err)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	done := make(chan error, 1)
	go func() { done <- sshd.Wait() }()
	select {
	case s := <-sig:
		_ = sshd.Process.Signal(s)
		<-done
		return nil
	case err := <-done:
		return fmt.Errorf("sshd exited: %v", err)
	}
}
