package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/auth"
	"github.com/ArtemyKessler/harness-as-a-code/internal/docker"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// realBin is an agent's own CLI in the image, bypassing the agent-exec wrapper (no session,
// no one-agent lock: signing in is not a session).
func realBin(agent string) string {
	return map[string]string{"claude-code": "/usr/local/lib/hac/real/claude", "codex": "/usr/local/lib/hac/real/codex"}[agent]
}

// nativeLogin, nativeLogout and nativeStatus are the agents' own sign-in commands
// (Claude Code 2.1.337, codex-cli 0.174.0; codex prints its status on stderr).
var (
	nativeLogin  = map[string][]string{"claude-code": {"auth", "login"}, "codex": {"login", "--device-auth"}}
	nativeLogout = map[string][]string{"claude-code": {"auth", "logout"}, "codex": {"logout"}}
)

func nativeStatus(agent string) []string {
	if agent == "codex" {
		return []string{"sh", "-c", realBin(agent) + " login status 2>&1"}
	}
	return []string{realBin(agent), "auth", "status", "--json"}
}

// AuthState is what an agent reports about its sign-in.
type AuthState struct {
	LoggedIn          bool
	Org, Expires, Raw string
}

func parseClaudeStatus(b []byte) AuthState {
	var v struct {
		LoggedIn         *bool  `json:"loggedIn"`
		LoginExpiresAt   any    `json:"loginExpiresAt"`
		OrgID            string `json:"orgId"`
		OrgUUID          string `json:"orgUuid"`
		OrganizationUUID string `json:"organizationUuid"`
	}
	if err := json.Unmarshal(b, &v); err != nil || v.LoggedIn == nil {
		return AuthState{Raw: firstLine(b)}
	}
	s := AuthState{LoggedIn: *v.LoggedIn, Org: v.OrgID}
	if s.Org == "" {
		s.Org = v.OrgUUID
	}
	if s.Org == "" {
		s.Org = v.OrganizationUUID
	}
	switch x := v.LoginExpiresAt.(type) {
	case string:
		s.Expires = x
	case float64:
		s.Expires = time.UnixMilli(int64(x)).UTC().Format(time.RFC3339)
	}
	return s
}

func parseCodexStatus(b []byte) AuthState {
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "Not logged in"):
			return AuthState{}
		case strings.HasPrefix(l, "Logged in"), strings.HasPrefix(l, "API key configured"):
			return AuthState{LoggedIn: true}
		}
	}
	return AuthState{Raw: firstLine(b)}
}

func firstLine(b []byte) string {
	l, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return requests.Sanitize(strings.TrimSpace(l))
}

func describeChoice(e spec.Harness, c spec.AuthChoice) string {
	if auth.KeyFile(c.Method) != "" {
		return fmt.Sprintf("%s secret=%s (%s)", c.Method, c.Secret, sourceKindOf(e.Secrets[c.Secret]))
	}
	return c.Method + " profile=" + c.Profile
}

func sourceKindOf(s spec.SecretSource) string {
	switch {
	case s.Env != "":
		return "env"
	case s.File != "":
		return "file"
	case s.Keychain != nil:
		return "keychain"
	}
	return "missing"
}

// agentStatus asks the running sandbox how agent is signed in.
func agentStatus(ctx context.Context, d Deps, p sandboxPaths, agent string) AuthState {
	args := append([]string{"exec", "-T", "--user", "agent", "agent"}, nativeStatus(agent)...)
	b, _ := d.Docker.Output(ctx, docker.Compose(p.project, p.compose, args...)...) // exits 1 when logged out
	if agent == "codex" {
		return parseCodexStatus(b)
	}
	return parseClaudeStatus(b)
}

// orgMismatch warns when the profile is signed in to another organization or workspace than
// auth_policy requires; the agent itself refuses it (agent login design §5.1).
func orgMismatch(e spec.Harness, agent string, c spec.AuthChoice, st AuthState, stderr io.Writer) {
	rule := e.AuthPolicy[agent]
	want := rule.Org
	if agent == "codex" {
		want = rule.Workspace
	}
	if want != "" && st.Org != "" && st.Org != want {
		fmt.Fprintf(stderr, "warning: %s profile %s is signed in to %s, auth_policy requires %s; use another profile (auth.%s.profile)\n",
			agent, c.Profile, st.Org, want, agent)
	}
}

// repairCredLinks moves credentials an agent saved by rename over its symlink into the login
// volume, in the running container, before the container goes away (failures are ignored:
// the next session start repairs as well).
func repairCredLinks(ctx context.Context, d Deps, p sandboxPaths, e spec.Harness) {
	choices := auth.Effective(e)
	for _, a := range sortedKeys(choices) {
		if choices[a].Method != auth.Subscription {
			continue
		}
		_ = d.Docker.Run(ctx, docker.IO{}, docker.Compose(p.project, p.compose,
			"exec", "-T", "--user", "agent", "agent", "/usr/local/lib/hac/hac", "auth", "repair", a)...)
	}
}

// authOrgWarnings runs after hac up: a failed or slow status is skipped silently.
func authOrgWarnings(ctx context.Context, d Deps, p sandboxPaths, e spec.Harness, stderr io.Writer) {
	choices := auth.Effective(e)
	for _, a := range sortedKeys(choices) {
		c := choices[a]
		r := e.AuthPolicy[a]
		if c.Method != auth.Subscription || (r.Org == "" && r.Workspace == "") {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		orgMismatch(e, a, c, agentStatus(cctx, d, p, a), stderr)
		cancel()
	}
}

func addAuthCommands(root, group *cobra.Command, dir *string, d Deps, stdout, stderr io.Writer) {
	load := func(agent string) (spec.Harness, map[string]spec.AuthChoice, sandboxPaths, error) {
		r, _, _, err := resolve(*dir)
		if err != nil {
			return spec.Harness{}, nil, sandboxPaths{}, err
		}
		e := r.Effective
		if _, ok := e.Agents[agent]; agent != "" && !ok {
			return e, nil, sandboxPaths{}, fmt.Errorf("agent %q is not declared in harness.yaml", agent)
		}
		p, err := pathsFor(*dir, d)
		return e, auth.Effective(e), p, err
	}
	event := func(name, body string, attrs map[string]any) {
		if err := hostEvent(*dir, d, name, body, attrs); err != nil {
			fmt.Fprintln(stderr, "hac: audit unavailable:", err)
		}
	}

	root.AddCommand(&cobra.Command{
		Use: "login <agent>", Short: "Sign an agent in inside the sandbox (subscription)",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			agent := args[0]
			e, choices, p, err := load(agent)
			if err != nil {
				return err
			}
			ch := choices[agent]
			if auth.KeyFile(ch.Method) != "" {
				fmt.Fprintf(stdout, "%s uses %s from secret %s (%s); no login needed\n", agent, ch.Method, ch.Secret, sourceKindOf(e.Secrets[ch.Secret]))
				return nil
			}
			if !agentRunning(c.Context(), d, p) {
				return fail(stderr, "the sandbox is not running: run hac up first")
			}
			if agent == "codex" {
				fmt.Fprintln(stdout, "if the device code is refused, enable device code login in ChatGPT security settings")
			}
			tty := "-T"
			if d.TTY {
				tty = "-it"
			}
			cmd := append([]string{"exec", tty, "--user", "agent", "agent", realBin(agent)}, nativeLogin[agent]...)
			lerr := d.Docker.Run(c.Context(), docker.IO{Stdin: d.Stdin, Stdout: stdout, Stderr: stderr}, docker.Compose(p.project, p.compose, cmd...)...)
			// the agent may have saved its credentials by rename over the symlink
			rerr := d.Docker.Run(c.Context(), docker.IO{Stdout: stderr, Stderr: stderr},
				docker.Compose(p.project, p.compose, "exec", "-T", "--user", "agent", "agent", "/usr/local/lib/hac/hac", "auth", "repair", agent)...)
			event(audit.AuthLogin, "agent sign-in", map[string]any{"hac.agent": agent, "hac.method": ch.Method, "hac.profile": ch.Profile, "hac.ok": lerr == nil && rerr == nil})
			if lerr != nil {
				if code := exitCodeOf(lerr); code != 0 {
					return exitError{code}
				}
				return lerr
			}
			if rerr != nil {
				return fmt.Errorf("restore the credentials link: %w", rerr)
			}
			st := agentStatus(c.Context(), d, p, agent)
			fmt.Fprintln(stdout, statusLine(e, agent, ch, st, true))
			orgMismatch(e, agent, ch, st, stderr)
			return nil
		},
	})

	group.AddCommand(&cobra.Command{
		Use: "status [agent]", Short: "Show how each agent signs in",
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			want := ""
			if len(args) == 1 {
				want = args[0]
			}
			e, choices, p, err := load(want)
			if err != nil {
				return err
			}
			running := agentRunning(c.Context(), d, p)
			var summary []string
			for _, a := range sortedKeys(choices) {
				if want != "" && a != want {
					continue
				}
				ch := choices[a]
				var st AuthState
				if running && ch.Method == auth.Subscription {
					st = agentStatus(c.Context(), d, p, a)
				}
				line := statusLine(e, a, ch, st, running)
				if !running && ch.Method == auth.Subscription {
					if d.Docker.Run(c.Context(), docker.IO{}, "volume", "inspect", auth.Volume(a, ch.Profile)) == nil {
						line += " (login volume exists)"
					} else {
						line += " (no login volume yet)"
					}
				}
				fmt.Fprintln(stdout, line)
				if running {
					orgMismatch(e, a, ch, st, stderr)
				}
				summary = append(summary, a+"="+ch.Method)
			}
			if want == "" {
				for _, l := range oauthStatusLines(e) {
					fmt.Fprintln(stdout, l)
				}
			}
			event(audit.AuthStatus, "sign-in status", map[string]any{"hac.auth": strings.Join(summary, ",")})
			return nil
		},
	})

	var profile string
	logout := &cobra.Command{
		Use: "logout <agent>", Short: "Sign an agent out and delete its login volume",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			agent := args[0]
			_, choices, p, err := load(agent)
			if err != nil {
				return err
			}
			ch := choices[agent]
			prof := profile
			if prof == "" {
				if ch.Method != auth.Subscription {
					fmt.Fprintf(stdout, "%s signs in with %s here; nothing to sign out (use --profile to remove a subscription login)\n", agent, ch.Method)
					return nil
				}
				prof = ch.Profile
			}
			if !auth.ValidProfile(prof) {
				return fail(stderr, "%q is not a profile name", prof)
			}
			name := auth.Volume(agent, prof)
			// refuse before signing anything out: a container holding the volume keeps it alive
			if users, _ := d.Docker.Output(c.Context(), "ps", "-aq", "--filter", "volume="+name); len(bytes.TrimSpace(users)) > 0 {
				return fail(stderr, "%s is used by sandbox containers: stop sandboxes using it first (hac down)", name)
			}
			if ch.Method == auth.Subscription && ch.Profile == prof {
				// the agent's own logout revokes the session; it runs in a one-shot container of this
				// project's agent image, which mounts this profile's volume
				cmd := append([]string{"run", "--rm", "--no-deps", "-T", "--user", "agent", "--entrypoint", realBin(agent), "agent"}, nativeLogout[agent]...)
				if err := d.Docker.Run(c.Context(), docker.IO{Stdout: stdout, Stderr: stderr}, docker.Compose(p.project, p.compose, cmd...)...); err != nil {
					fmt.Fprintf(stderr, "warning: %s logout did not run (%v); removing the login volume anyway\n", agent, err)
				}
			}
			var errb bytes.Buffer
			rmErr := d.Docker.Run(c.Context(), docker.IO{Stderr: &errb}, "volume", "rm", name)
			event(audit.AuthLogout, "agent sign-out", map[string]any{"hac.agent": agent, "hac.profile": prof, "hac.ok": rmErr == nil})
			if rmErr != nil {
				if strings.Contains(errb.String(), "no such volume") {
					fmt.Fprintf(stdout, "%s: no login volume %s\n", agent, name)
					return nil
				}
				return fail(stderr, "could not remove %s: stop sandboxes using it first (hac down)", name)
			}
			fmt.Fprintf(stdout, "%s: signed out, removed %s\n", agent, name)
			return nil
		},
	}
	logout.Flags().StringVar(&profile, "profile", "", "profile to sign out (default: the one this project uses)")
	root.AddCommand(logout)
}

func statusLine(e spec.Harness, agent string, ch spec.AuthChoice, st AuthState, running bool) string {
	line := agent + ": " + describeChoice(e, ch)
	switch {
	case ch.Method != auth.Subscription:
		return line + " — key from the secret source"
	case !running:
		return line + " — sandbox not running"
	case st.Raw != "":
		return line + " — " + st.Raw
	case !st.LoggedIn:
		return line + " — not signed in (hac login " + agent + ")"
	}
	line += " — signed in"
	var more []string
	if st.Org != "" {
		more = append(more, "org "+st.Org)
	}
	if st.Expires != "" {
		more = append(more, "until "+st.Expires)
	}
	if len(more) > 0 {
		line += " (" + strings.Join(more, ", ") + ")"
	}
	return line
}
