package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

type cmdCall struct {
	name string
	args []string
}

func fakeHostCmd(out string, err error, calls *[]cmdCall) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		*calls = append(*calls, cmdCall{name, args})
		return []byte(out), err
	}
}

func kc(service, account string) spec.SecretSource {
	return spec.SecretSource{Keychain: &spec.Keychain{Service: service, Account: account}}
}

func TestKeychainLinux(t *testing.T) {
	var calls []cmdCall
	d := Deps{GOOS: "linux", HostCmd: fakeHostCmd("s3cr3t\n", nil, &calls)}
	v, err := resolveSecret(context.Background(), d, "K", kc("openai", "work"))
	if err != nil || v != "s3cr3t" {
		t.Fatalf("v=%q err=%v", v, err)
	}
	want := []cmdCall{{"secret-tool", []string{"lookup", "service", "openai", "account", "work"}}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v", calls)
	}
}

func TestKeychainDarwin(t *testing.T) {
	var calls []cmdCall
	d := Deps{GOOS: "darwin", HostCmd: fakeHostCmd("s3cr3t\n", nil, &calls)}
	v, err := resolveSecret(context.Background(), d, "K", kc("openai", "work"))
	if err != nil || v != "s3cr3t" {
		t.Fatalf("v=%q err=%v", v, err)
	}
	want := []cmdCall{{"security", []string{"find-generic-password", "-s", "openai", "-a", "work", "-w"}}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v", calls)
	}
}

func TestKeychainNoAccount(t *testing.T) {
	for goos, want := range map[string][]string{
		"linux":  {"lookup", "service", "openai"},
		"darwin": {"find-generic-password", "-s", "openai", "-w"},
	} {
		var calls []cmdCall
		d := Deps{GOOS: goos, HostCmd: fakeHostCmd("x", nil, &calls)}
		if _, err := resolveSecret(context.Background(), d, "K", kc("openai", "")); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(calls[0].args, want) {
			t.Fatalf("%s: %v", goos, calls[0].args)
		}
	}
}

func TestKeychainMissingTool(t *testing.T) {
	var calls []cmdCall
	d := Deps{GOOS: "linux", HostCmd: fakeHostCmd("", &exec.Error{Name: "secret-tool", Err: exec.ErrNotFound}, &calls)}
	_, err := resolveSecret(context.Background(), d, "K", kc("openai", ""))
	if err == nil || !strings.Contains(err.Error(), "secret-tool") || !strings.Contains(err.Error(), "install") {
		t.Fatalf("err = %v", err)
	}
}

func TestKeychainNoEntry(t *testing.T) {
	var calls []cmdCall
	exitErr := exec.Command("sh", "-c", "exit 1").Run()
	d := Deps{GOOS: "linux", HostCmd: fakeHostCmd("hunter2", exitErr, &calls)}
	_, err := resolveSecret(context.Background(), d, "K", kc("openai", "work"))
	if err == nil || !strings.Contains(err.Error(), "secret-tool store") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatal("command output leaked into the error")
	}
	d.HostCmd = fakeHostCmd("\n", nil, &calls)
	if _, err := resolveSecret(context.Background(), d, "K", kc("openai", "work")); err == nil {
		t.Fatal("empty keychain value accepted")
	}
	d.GOOS = "windows"
	if _, err := resolveSecret(context.Background(), d, "K", kc("openai", "")); err == nil || !strings.Contains(err.Error(), "macOS and Linux") {
		t.Fatalf("windows err = %v", err)
	}
}

func TestKeychainForMCPSecret(t *testing.T) {
	var calls []cmdCall
	d := Deps{GOOS: "linux", HostCmd: fakeHostCmd("tok\n", nil, &calls), Getenv: func(string) string { return "" }}
	p := sandboxPaths{state: t.TempDir()}
	e := spec.Harness{MCP: map[string]spec.MCP{"github": {Secrets: []string{"GITHUB_TOKEN"}}},
		Secrets: map[string]spec.SecretSource{"GITHUB_TOKEN": kc("gh", "")}}
	if err := writeSecrets(context.Background(), p, d, e, io.Discard); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(p.state, "secrets", "github", "GITHUB_TOKEN"))
	if err != nil || string(b) != "tok" {
		t.Fatalf("%q %v", b, err)
	}
}
