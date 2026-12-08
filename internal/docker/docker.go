// Package docker runs the docker CLI. Everything else reaches Docker through Runner.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// IO wires a docker command to the terminal (nil fields are discarded / empty).
type IO struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Env            []string // extra NAME=value for the docker process (values never go on argv)
}

// Runner executes docker commands.
type Runner interface {
	Run(ctx context.Context, st IO, args ...string) error
	Output(ctx context.Context, args ...string) ([]byte, error)
}

type execRunner struct{}

// Exec returns the Runner that calls the docker binary on PATH.
func Exec() Runner { return execRunner{} }

func (execRunner) Run(ctx context.Context, st IO, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = st.Stdin, st.Stdout, st.Stderr
	if len(st.Env) > 0 {
		cmd.Env = append(os.Environ(), st.Env...)
	}
	return cmd.Run()
}

func (execRunner) Output(ctx context.Context, args ...string) ([]byte, error) {
	var errb bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out, nil
}

// ImageCommand returns the image's Entrypoint followed by its Cmd.
func ImageCommand(ctx context.Context, r Runner, ref string) ([]string, error) {
	out, err := r.Output(ctx, "image", "inspect", "--format", "{{json .Config}}", ref)
	if err != nil {
		return nil, err
	}
	var cfg struct{ Entrypoint, Cmd []string }
	if err := json.Unmarshal(bytes.TrimSpace(out), &cfg); err != nil {
		return nil, fmt.Errorf("inspect %s: %w", ref, err)
	}
	return append(cfg.Entrypoint, cfg.Cmd...), nil
}

// Compose builds the arguments of a docker compose command for one sandbox.
func Compose(project, file string, args ...string) []string {
	return append([]string{"compose", "-p", project, "-f", file}, args...)
}
