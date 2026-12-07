// Package mcpcatalog knows the hosts, secrets and sign-in of popular MCP servers (import design §4.3).
// It only suggests: whatever it proposes must still be written into the declaration by a person.
package mcpcatalog

import (
	"net/url"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Entry describes one known server. Key is "npm:<name>", "pypi:<name>" or "url:<host>".
type Entry struct {
	Key     string
	Hosts   []string // egress the server needs (besides the url host for remote servers)
	Secrets []string // secret names the server reads
	Auth    string   // remote servers: header | oauth
	Hint    string
}

// entries come from each server's README (checked 2026-12-07).
var entries = []Entry{
	{Key: "npm:@modelcontextprotocol/server-github", Hosts: []string{"api.github.com"}, Secrets: []string{"GITHUB_PERSONAL_ACCESS_TOKEN"}},
	{Key: "url:api.githubcopilot.com", Auth: spec.AuthHeader, Secrets: []string{"GITHUB_PERSONAL_ACCESS_TOKEN"}, Hint: "header Authorization: Bearer ${GITHUB_PERSONAL_ACCESS_TOKEN}"},
	{Key: "npm:@modelcontextprotocol/server-gitlab", Hosts: []string{"gitlab.com"}, Secrets: []string{"GITLAB_PERSONAL_ACCESS_TOKEN"}, Hint: "self-hosted GitLab: use your GITLAB_API_URL host instead"},
	{Key: "npm:@modelcontextprotocol/server-filesystem", Hint: "needs no network; mount the clone with mounts: [workspace:ro] or [workspace:rw] and pass /workspace as the argument"},
	{Key: "pypi:mcp-server-fetch", Hint: "fetches arbitrary URLs: list every host it may read"},
	{Key: "npm:@modelcontextprotocol/server-postgres", Hint: "needs your database host and port, e.g. db.internal:5432"},
	{Key: "npm:@modelcontextprotocol/server-slack", Hosts: []string{"slack.com"}, Secrets: []string{"SLACK_BOT_TOKEN"}},
	{Key: "npm:@modelcontextprotocol/server-brave-search", Hosts: []string{"api.search.brave.com"}, Secrets: []string{"BRAVE_API_KEY"}},
	{Key: "npm:@sentry/mcp-server", Hosts: []string{"sentry.io"}, Secrets: []string{"SENTRY_ACCESS_TOKEN"}, Hint: "self-hosted Sentry: use your Sentry host"},
	{Key: "url:mcp.sentry.dev", Auth: spec.AuthOAuth},
	{Key: "url:mcp.linear.app", Auth: spec.AuthOAuth},
	{Key: "url:mcp.notion.com", Auth: spec.AuthOAuth},
	{Key: "url:mcp.atlassian.com", Auth: spec.AuthOAuth},
	{Key: "npm:@upstash/context7-mcp", Hosts: []string{"context7.com"}, Hint: "an API key (CONTEXT7_API_KEY) is optional"},
	{Key: "url:mcp.context7.com", Auth: spec.AuthHeader, Secrets: []string{"CONTEXT7_API_KEY"}, Hint: "header CONTEXT7_API_KEY: ${CONTEXT7_API_KEY}"},
	{Key: "npm:@playwright/mcp", Hint: "the browser reaches the sites it visits: list them; the app under test is reachable on the sandbox network"},
}

func find(key string) (Entry, bool) {
	for _, e := range entries {
		if e.Key == key {
			return e, true
		}
	}
	return Entry{}, false
}

// ForPackage finds a package server ("npm" or "pypi"); PyPI names compare case-insensitively.
func ForPackage(eco, name string) (Entry, bool) {
	if eco == "pypi" {
		name = strings.ToLower(strings.ReplaceAll(name, "_", "-"))
	}
	return find(eco + ":" + name)
}

// ForURL finds a remote server by the host of its URL.
func ForURL(raw string) (Entry, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return Entry{}, false
	}
	return find("url:" + strings.ToLower(u.Hostname()))
}

// ForMCP finds the entry of a declared package or url server.
func ForMCP(m spec.MCP) (Entry, bool) {
	switch m.Kind() {
	case "package":
		p, err := spec.ParsePackage(m.Package)
		if err != nil {
			return Entry{}, false
		}
		return ForPackage(p.Eco, p.Name)
	case "url":
		return ForURL(m.URL)
	}
	return Entry{}, false
}
