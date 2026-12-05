package incontainer

import (
	"reflect"
	"testing"
)

func TestInitCommands(t *testing.T) {
	keygen := []string{"sh", "-c", "test -f /var/lib/hac-ssh/ssh_host_ed25519_key || ssh-keygen -q -t ed25519 -N '' -f /var/lib/hac-ssh/ssh_host_ed25519_key"}
	lock := []string{"sh", "-c", "mkdir -p /run/hac /run/sshd && touch /run/hac/agent.lock && chown agent /run/hac/agent.lock && chmod 0644 /run/hac/agent.lock"}
	want := [][]string{lock, keygen}
	if got := InitCommands(false); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	want = [][]string{{"update-ca-certificates"}, lock, keygen}
	if got := InitCommands(true); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}
