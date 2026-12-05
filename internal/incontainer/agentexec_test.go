//go:build unix

package incontainer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("HAC_TEST_AGENTEXEC") == "1" {
		dir := os.Getenv("HAC_TEST_DIR")
		err := AgentExec(filepath.Join(dir, "agent.lock"), filepath.Join(dir, "real"), "claude-code", []string{"30"})
		os.Stderr.WriteString(err.Error())
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func TestAgentExecSecondFails(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "real"), 0o755)
	// the "agent" holds the lock by sleeping; it must also see HAC_SANDBOX=1
	os.WriteFile(filepath.Join(dir, "real", "claude"), []byte("#!/bin/sh\necho \"$HAC_SANDBOX\" > \"$(dirname \"$0\")/../sandbox\"\nexec sleep \"$1\"\n"), 0o755)
	first := exec.Command(os.Args[0])
	first.Env = append(os.Environ(), "HAC_TEST_AGENTEXEC=1", "HAC_TEST_DIR="+dir)
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	defer first.Process.Kill()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, _ := os.ReadFile(filepath.Join(dir, "sandbox")); strings.TrimSpace(string(b)) == "1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first agent did not start with HAC_SANDBOX=1")
		}
		time.Sleep(20 * time.Millisecond)
	}
	err := AgentExec(filepath.Join(dir, "agent.lock"), filepath.Join(dir, "real"), "codex", nil)
	if err == nil || !strings.Contains(err.Error(), "another agent session is running in this sandbox (claude-code pid ") ||
		!strings.Contains(err.Error(), "one agent per sandbox") {
		t.Fatalf("got %v", err)
	}
}

func TestAgentExecUnknownAgent(t *testing.T) {
	if err := AgentExec(filepath.Join(t.TempDir(), "l"), "/x", "cursor", nil); err == nil || !strings.Contains(err.Error(), "cursor") {
		t.Fatal(err)
	}
}
