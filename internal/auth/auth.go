// Package auth holds the tables of agent sign-in (agent login design): methods, login hosts,
// login volumes, key files and the HAC_AUTH value the agent container reads.
package auth

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

const (
	Subscription   = "subscription"
	SetupToken     = "setup_token"
	APIKey         = "api_key"
	DefaultProfile = "default"

	VolumeDir = "/var/lib/hac/auth" // login volume of <agent> at VolumeDir/<agent>
	RunDir    = "/run/hac/auth"     // key files of <agent> at RunDir/<agent>/<KeyFile>
	Env       = "HAC_AUTH"
	agentHome = "/home/agent"
)

var methods = map[string][]string{
	"claude-code": {Subscription, SetupToken, APIKey},
	"codex":       {Subscription, APIKey},
}

// hosts each method needs from inside the sandbox. Sources (2026-12-06):
// code.claude.com/docs/en/network-config ("Network access requirements": api.anthropic.com,
// claude.ai account auth, platform.claude.com token exchange and refresh; the browser part of
// sign-in runs on the host) and learn.chatgpt.com/docs/auth (ChatGPT sign-in and refresh via
// auth.openai.com, ChatGPT-plan traffic via chatgpt.com; API keys use api.openai.com).
var hosts = map[string]map[string][]string{
	"claude-code": {
		Subscription: {"api.anthropic.com", "claude.ai", "platform.claude.com"},
		SetupToken:   {"api.anthropic.com", "claude.ai", "platform.claude.com"},
		APIKey:       {"api.anthropic.com"},
	},
	"codex": {
		Subscription: {"auth.openai.com", "chatgpt.com"},
		APIKey:       {"api.openai.com"},
	},
}

// credFiles are each agent's credentials file, relative to the agent's home and its volume.
var credFiles = map[string][2]string{
	"claude-code": {".claude/.credentials.json", ".credentials.json"},
	"codex":       {".codex/auth.json", "auth.json"},
}

var profileRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// Methods lists the sign-in methods agent supports.
func Methods(agent string) []string { return slices.Clone(methods[agent]) }

// Hosts lists the login hosts of agent's method, sorted.
func Hosts(agent, method string) []string { return slices.Clone(hosts[agent][method]) }

// Volume is the Docker volume holding agent's subscription login for profile.
func Volume(agent, profile string) string { return "hac-auth-" + agent + "-" + profile }

// ValidProfile reports whether p can name a login volume.
func ValidProfile(p string) bool { return profileRE.MatchString(p) }

// KeyFile is the file name under RunDir/<agent> holding method's secret ("" = none).
func KeyFile(method string) string {
	switch method {
	case APIKey:
		return "api_key"
	case SetupToken:
		return "oauth_token"
	}
	return ""
}

// CredFile returns the agent's credentials path (a symlink in the image) and its target in the volume.
func CredFile(agent string) (link, target string) {
	f := credFiles[agent]
	return path.Join(agentHome, f[0]), path.Join(VolumeDir, agent, f[1])
}

// MCPCredFile is where an agent keeps remote MCP OAuth tokens when they are not in CredFile
// (Codex: mcp_oauth_credentials_store = "file"); ok is false when CredFile holds them.
func MCPCredFile(agent string) (link, target string, ok bool) {
	if agent != "codex" {
		return "", "", false
	}
	return path.Join(agentHome, ".codex/.credentials.json"), path.Join(VolumeDir, agent, ".credentials.json"), true
}

// CredRel returns the credentials file relative to the agent's home and to its login volume.
func CredRel(agent string) (home, volume string) {
	f := credFiles[agent]
	return f[0], f[1]
}

// Effective gives every declared agent its sign-in choice: the personal one or a subscription
// with the default profile.
func Effective(e spec.Harness) map[string]spec.AuthChoice {
	out := map[string]spec.AuthChoice{}
	for a := range e.Agents {
		c, ok := e.Auth[a]
		if !ok || c.Method == "" {
			c.Method = Subscription
		}
		if c.Method == Subscription && c.Profile == "" {
			c.Profile = DefaultProfile
		}
		out[a] = c
	}
	return out
}

// EnvValue renders choices as HAC_AUTH: "agent=method[:profile]" sorted by agent, comma-joined.
func EnvValue(choices map[string]spec.AuthChoice) string {
	var parts []string
	for a, c := range choices {
		v := a + "=" + c.Method
		if c.Method == Subscription {
			v += ":" + c.Profile
		}
		parts = append(parts, v)
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// ParseEnv reads a HAC_AUTH value (secret names are not part of it).
func ParseEnv(s string) map[string]spec.AuthChoice {
	out := map[string]spec.AuthChoice{}
	for _, part := range strings.Split(s, ",") {
		a, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		m, p, _ := strings.Cut(v, ":")
		out[a] = spec.AuthChoice{Method: m, Profile: p}
	}
	return out
}
