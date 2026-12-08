package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Under the sandbox state dir: generated values (one file per name) and the env files
// compose reads (dev services design §4.2, §4.3).
const (
	GeneratedDir = "generated"
	EnvDir       = "env"
)

const genAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// newGenValue draws 32 characters from genAlphabet without modulo bias.
func newGenValue(rnd io.Reader) (string, error) {
	out := make([]byte, 0, 32)
	buf := make([]byte, 64)
	for len(out) < 32 {
		if _, err := io.ReadFull(rnd, buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if int(b) < 256-256%len(genAlphabet) && len(out) < 32 {
				out = append(out, genAlphabet[int(b)%len(genAlphabet)])
			}
		}
	}
	return string(out), nil
}

// ensureGenerated returns the generated values of names, creating the missing ones. Existing
// values are never rewritten or deleted: a service's data volume was initialized with them.
func ensureGenerated(stateDir string, names []string, rnd io.Reader) (map[string]string, error) {
	dir := filepath.Join(stateDir, GeneratedDir)
	out := map[string]string{}
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err == nil {
			out[n] = string(b)
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		v, err := newGenValue(rnd)
		if err != nil {
			return nil, fmt.Errorf("generate %s: %w", n, err)
		}
		if err := writePrivate(dir, n, v); err != nil {
			return nil, err
		}
		out[n] = v
	}
	return out, nil
}

// envFile renders a compose env file: KEY='value' lines, sorted. Compose reads single-quoted
// values literally, so such a value cannot hold a quote or a line break; the error names the
// variable only, never the value.
func envFile(vars map[string]string) ([]byte, error) {
	var b strings.Builder
	for _, k := range sortedKeys(vars) {
		v := vars[k]
		if strings.ContainsAny(v, "'\n\r") {
			return nil, fmt.Errorf("env %s: value contains a quote or newline, which an env file cannot carry", k)
		}
		b.WriteString(k + "='" + v + "'\n")
	}
	return []byte(b.String()), nil
}

// writeDevEnv creates missing generated values, resolves agent_env from the personal sources
// and writes <state>/env/{agent,exec,svc-<name>}.env (dev services design §4.2–§4.5).
func writeDevEnv(ctx context.Context, p sandboxPaths, d Deps, e spec.Harness, stdout io.Writer) error {
	agentVars := map[string]string{}
	for _, k := range e.AgentEnv {
		src, ok := e.Secrets[k]
		if !ok || (src.Env == "" && src.File == "" && src.Keychain == nil) {
			return violation(stdout, "secrets.missing", "agent_env",
				fmt.Sprintf("agent_env %s has no source: add secrets: {%s: {env: %s}} (or file/keychain) to harness.local.yaml", k, k, k))
		}
		v, err := resolveSecret(ctx, d, k, src)
		if err != nil {
			return step("agent_env", err)
		}
		if v == "" {
			return violation(stdout, "secrets.missing", "agent_env", fmt.Sprintf("agent_env %s is empty", k))
		}
		agentVars[k] = v
	}
	gen, err := ensureGenerated(p.state, e.Generated, d.Rand)
	if err != nil {
		return step("generated", err)
	}
	for k, v := range e.AppEnv {
		agentVars[k] = spec.ExpandGen(v, gen)
	}
	files := map[string][]byte{}
	b, err := envFile(agentVars)
	if err != nil {
		return step("env", err)
	}
	files["agent.env"], files["exec.env"] = b, b
	for n, s := range e.Services {
		vars := map[string]string{}
		for k, v := range s.Env {
			vars[k] = spec.ExpandGen(v, gen)
		}
		if files["svc-"+n+".env"], err = envFile(vars); err != nil {
			return step("env", fmt.Errorf("services.%s: %w", n, err))
		}
	}
	dir := filepath.Join(p.state, EnvDir)
	old, _ := os.ReadDir(dir)
	for _, f := range old {
		if _, keep := files[f.Name()]; !keep {
			if err := os.Remove(filepath.Join(dir, f.Name())); err != nil {
				return step("env", err)
			}
		}
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		if err := writePrivate(dir, n, string(files[n])); err != nil {
			return step("env", err)
		}
	}
	return nil
}

// agentEnvSources hashes where each agent_env value comes from (never the values), so the
// journal shows when a key's source changed (dev services design §4.5).
func agentEnvSources(e spec.Harness) string {
	var lines []string
	for _, k := range e.AgentEnv {
		src := e.Secrets[k]
		where := "env:" + src.Env
		switch {
		case src.File != "":
			where = "file:" + src.File
		case src.Keychain != nil:
			where = "keychain:" + src.Keychain.Service + "/" + src.Keychain.Account
		}
		lines = append(lines, k+"="+where)
	}
	slices.Sort(lines)
	return sha([]byte(strings.Join(lines, "\n")))
}

// reportUnreadyServices prints the log tail of every sandbox service that did not get ready.
func reportUnreadyServices(ctx context.Context, dk docker.Runner, p sandboxPaths, e spec.Harness, stdout io.Writer) {
	if len(e.Services) == 0 {
		return
	}
	states, err := servicesState(ctx, dk, p)
	if err != nil {
		return
	}
	for _, n := range sortedKeys(e.Services) {
		if st := states[n]; st != "running" {
			fmt.Fprintf(stdout, "service %s is not ready (%s); last log lines:\n", n, st)
			_ = dk.Run(ctx, docker.IO{Stdout: stdout, Stderr: stdout}, docker.Compose(p.project, p.compose, "logs", "--tail", "50", n)...)
		}
	}
}

// resetService drops a service's data volume and starts it again (dev services design §4.4).
func resetService(ctx context.Context, d Deps, p sandboxPaths, e spec.Harness, name string, stdout, stderr io.Writer) error {
	sv, ok := e.Services[name]
	if !ok {
		return fmt.Errorf("no service %q; declared: %s", name, strings.Join(sortedKeys(e.Services), ", "))
	}
	quiet := docker.IO{Stdout: stderr, Stderr: stderr}
	if err := d.Docker.Run(ctx, quiet, docker.Compose(p.project, p.compose, "rm", "-sf", name)...); err != nil {
		return fmt.Errorf("stop %s: %w", name, err)
	}
	if sv.Data != "" {
		if err := d.Docker.Run(ctx, quiet, "volume", "rm", p.project+"-svc-"+name); err != nil {
			return fmt.Errorf("remove the data of %s: %w", name, err)
		}
	} else {
		fmt.Fprintf(stdout, "service %s keeps no data volume; restarting it\n", name)
	}
	if err := d.Docker.Run(ctx, quiet, docker.Compose(p.project, p.compose, "up", "-d", "--wait", name)...); err != nil {
		reportUnreadyServices(ctx, d.Docker, p, spec.Harness{Services: map[string]spec.Service{name: sv}}, stdout)
		return fmt.Errorf("start %s: %w", name, err)
	}
	fmt.Fprintf(stdout, "service %s reset\n", name)
	return nil
}
