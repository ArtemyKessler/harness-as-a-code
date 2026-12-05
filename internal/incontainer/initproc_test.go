package incontainer

import (
	"reflect"
	"testing"
)

func TestInitCommands(t *testing.T) {
	keygen := []string{"sh", "-c", "test -f /var/lib/hac-ssh/ssh_host_ed25519_key || ssh-keygen -q -t ed25519 -N '' -f /var/lib/hac-ssh/ssh_host_ed25519_key"}
	lock := []string{"sh", "-c", "mkdir -p /run/hac /run/sshd && touch /run/hac/agent.lock && chown agent /run/hac/agent.lock && chmod 0644 /run/hac/agent.lock"}
	want := [][]string{lock, keygen}
	if got := InitCommands(false, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	want = [][]string{{"update-ca-certificates"}, lock, keygen}
	if got := InitCommands(true, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

// A new named volume is root-owned; the agent must be able to write its dependency dirs.
func TestInitCommandsChownVolumes(t *testing.T) {
	got := InitCommands(false, []string{"/workspace/node_modules", "/home/agent/.cache"})
	want := []string{"chown", "agent:", "/workspace/node_modules", "/home/agent/.cache"}
	if !reflect.DeepEqual(got[len(got)-1], want) {
		t.Fatalf("got %q", got)
	}
}

// ssh sessions (Claude Desktop) get the container's environment: PATH to the agent wrappers, proxies, CA, git identity.
func TestSSHEnvConf(t *testing.T) {
	got := SSHEnvConf([]string{"PATH=/a:/b", "HOME=/root", "HTTPS_PROXY=http://egress-agent:3128", "GIT_AUTHOR_NAME=E2E Dev",
		"HOSTNAME=sandbox", "BAD=a\"b", "HAC_SANDBOX=1"})
	want := `SetEnv "GIT_AUTHOR_NAME=E2E Dev" "HAC_SANDBOX=1" "HTTPS_PROXY=http://egress-agent:3128" "PATH=/a:/b"` + "\n"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	// sshd takes only the first SetEnv line, and Include reads sshd_config.d in lexical order
	if !(SSHEnvFile < "/etc/ssh/sshd_config.d/hac.conf") {
		t.Fatalf("%s sorts after hac.conf", SSHEnvFile)
	}
}
