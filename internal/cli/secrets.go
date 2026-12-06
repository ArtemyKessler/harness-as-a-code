package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// resolveSecret reads a personal secret from its source: env, file or the OS keychain.
// Errors never carry what a command printed: it may be the secret.
func resolveSecret(ctx context.Context, d Deps, name string, src spec.SecretSource) (string, error) {
	switch {
	case src.Env != "":
		return d.Getenv(src.Env), nil
	case src.File != "":
		f := src.File
		if rest, ok := strings.CutPrefix(f, "~/"); ok {
			f = filepath.Join(d.Home, rest)
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("secret %s: %w", name, err)
		}
		return strings.TrimRight(string(b), "\n"), nil
	case src.Keychain != nil:
		return keychain(ctx, d, name, *src.Keychain)
	}
	return "", fmt.Errorf("secret %s has no source in harness.local.yaml", name)
}

func keychain(ctx context.Context, d Deps, name string, k spec.Keychain) (string, error) {
	var tool, install string
	var args []string
	var create string
	switch d.GOOS {
	case "darwin":
		tool, install = "security", "it ships with macOS"
		args = []string{"find-generic-password", "-s", k.Service}
		create = "security add-generic-password -s " + k.Service
		if k.Account != "" {
			args = append(args, "-a", k.Account)
			create += " -a " + k.Account
		}
		args = append(args, "-w")
		create += " -w"
	case "linux":
		tool, install = "secret-tool", "install libsecret-tools (Debian/Ubuntu) or libsecret (Fedora, Arch)"
		args = []string{"lookup", "service", k.Service}
		create = "secret-tool store --label=" + name + " service " + k.Service
		if k.Account != "" {
			args = append(args, "account", k.Account)
			create += " account " + k.Account
		}
	default:
		return "", fmt.Errorf("secret %s: keychain sources are supported on macOS and Linux (on Windows run hac in WSL)", name)
	}
	where := "service=" + k.Service
	if k.Account != "" {
		where += " account=" + k.Account
	}
	out, err := d.HostCmd(ctx, tool, args...)
	if errors.Is(err, exec.ErrNotFound) {
		return "", fmt.Errorf("secret %s: %s not found: %s", name, tool, install)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "", fmt.Errorf("secret %s: no keychain entry %s (%s exited %d); create it with: %s", name, where, tool, exit.ExitCode(), create)
	}
	if err != nil {
		return "", fmt.Errorf("secret %s: %s failed", name, tool)
	}
	v := strings.TrimRight(string(out), "\r\n")
	if v == "" {
		return "", fmt.Errorf("secret %s: keychain entry %s is empty; create it with: %s", name, where, create)
	}
	return v, nil
}

// writeSecrets materializes each MCP's declared secrets from its personal-layer source.
func writeSecrets(ctx context.Context, p sandboxPaths, d Deps, e spec.Harness, stdout io.Writer) error {
	root := filepath.Join(p.state, "secrets")
	if err := os.RemoveAll(root); err != nil {
		return step("secrets", err)
	}
	for _, name := range sortedKeys(e.MCP) {
		for _, sec := range e.MCP[name].Secrets {
			src, ok := e.Secrets[sec]
			if !ok || (src.Env == "" && src.File == "" && src.Keychain == nil) {
				return violation(stdout, "secrets.missing", "mcp."+name+".secrets",
					fmt.Sprintf("mcp %s: secret %s has no source in harness.local.yaml", name, sec))
			}
			val, err := resolveSecret(ctx, d, sec, src)
			if err != nil {
				return step("secrets", fmt.Errorf("mcp %s: %w", name, err))
			}
			if val == "" {
				return violation(stdout, "secrets.missing", "mcp."+name+".secrets", fmt.Sprintf("mcp %s: secret %s is empty", name, sec))
			}
			if err := writePrivate(filepath.Join(root, name), sec, val); err != nil {
				return step("secrets", err)
			}
		}
	}
	return nil
}

// writePrivate writes dir/name (0600) inside a 0700 dir.
func writePrivate(dir, name, val string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), []byte(val), 0o600)
}
