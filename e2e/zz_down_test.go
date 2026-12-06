//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

// 26 (last: it removes the sandbox). down --volumes keeps unsaved work in the clone unless --force.
func TestDownVolumesGuard(t *testing.T) {
	requireUp(t)
	agentOut(t, "echo wip > wip.txt")
	vol := e.project + "-workspace"
	if code, out, errOut := e.hac("down", "--volumes"); code != 1 || !strings.Contains(out, "uncommitted changes") {
		t.Fatalf("down --volumes: %d %q %q", code, out, errOut)
	}
	if code, _, _ := e.cmd("docker", "volume", "inspect", vol); code != 0 {
		t.Fatal("the clone volume was removed")
	}
	if code, out, errOut := e.hac("down", "--volumes", "--force"); code != 0 {
		t.Fatalf("down --volumes --force: %d %q %q", code, out, errOut)
	}
	e.up = false
	if code, _, _ := e.cmd("docker", "volume", "inspect", vol); code == 0 {
		t.Error("the clone volume survived --force")
	}
}
