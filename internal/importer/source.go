// Package importer turns an existing project's Claude Code and Codex configuration into harness drafts
// (hac import design §5).
package importer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"

	"github.com/pelletier/go-toml/v2"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// Layer is the draft a source goes to.
type Layer int

const (
	Team     Layer = iota // harness.yaml
	Personal              // harness.local.yaml
)

// Origin says where an imported item came from. File is repository-relative or ~/… for the home directory.
type Origin struct {
	File  string
	Key   string
	Layer Layer
}

// Server is an MCP server as a source declares it.
type Server struct {
	Name       string
	Origin     Origin
	Command    string
	Args       []string
	Env        map[string]string
	Type       string // stdio | http | sse
	URL        string
	Headers    map[string]string
	BearerEnv  string            // Codex bearer_token_env_var
	EnvHeaders map[string]string // Codex env_http_headers: header → env var
}

// HookCmd is one command hook of an agent's settings.
type HookCmd struct {
	Event, Matcher, Command string
	Origin                  Origin
}

// Note is a line of the import report.
type Note struct {
	Origin  Origin
	Text    string
	Carried bool // the item was carried over: the note is a caveat, not a loss
}

// Settings are the non-MCP settings of one layer.
type Settings struct {
	Allow, Deny, Ask []string
	Hooks            []HookCmd
	Model            map[string]string // agent → model
	Env              map[string]string
	Other            []Note // settings with no harness equivalent
	Origin           map[string]Origin
}

// PersonalFile is a user-level instruction file or skill directory.
type PersonalFile struct {
	Path  string // ~/…
	Kind  string // instructions | skill
	Agent string
}

// Sources is everything import read.
type Sources struct {
	Servers        []Server
	Team, Personal Settings
	Instructions   []PersonalFile
	Problems       []Note
}

type claudeServer struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

type claudeHook struct {
	Matcher string `json:"matcher"`
	Hooks   []struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	} `json:"hooks"`
}

type claudeSettings struct {
	Model       string            `json:"model"`
	Env         map[string]string `json:"env"`
	Permissions struct {
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
		Ask   []string `json:"ask"`
	} `json:"permissions"`
	Hooks      map[string][]claudeHook `json:"hooks"`
	MCPServers map[string]claudeServer `json:"mcpServers"`
}

type codexServer struct {
	Command        string            `toml:"command"`
	Args           []string          `toml:"args"`
	Env            map[string]string `toml:"env"`
	URL            string            `toml:"url"`
	BearerEnv      string            `toml:"bearer_token_env_var"`
	BearerToken    string            `toml:"bearer_token"`
	HTTPHeaders    map[string]string `toml:"http_headers"`
	EnvHTTPHeaders map[string]string `toml:"env_http_headers"`
}

type codexConfig struct {
	Model          string                 `toml:"model"`
	ApprovalPolicy string                 `toml:"approval_policy"`
	SandboxMode    string                 `toml:"sandbox_mode"`
	MCPServers     map[string]codexServer `toml:"mcp_servers"`
}

type reader struct {
	s *Sources
}

func (r reader) problem(file string, err error) {
	r.s.Problems = append(r.s.Problems, Note{Origin: Origin{File: file}, Text: fmt.Sprintf("%s не прочитан: %v", file, err)})
}

// load reads and decodes one file; a missing file is not a problem.
func (r reader) load(fsys fs.FS, name, label string, decode func([]byte, any) error, v any) bool {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		if !isNotExist(err) {
			r.problem(label, err)
		}
		return false
	}
	if err := decode(b, v); err != nil {
		r.problem(label, err)
		return false
	}
	return true
}

func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

func (r reader) settings(l Layer) *Settings {
	if l == Team {
		return &r.s.Team
	}
	return &r.s.Personal
}

func (r reader) claudeServers(file string, l Layer, m map[string]claudeServer) {
	for _, name := range sortedKeys(m) {
		c := m[name]
		t := c.Type
		if t == "" {
			t = "stdio"
			if c.URL != "" {
				t = "http"
			}
		}
		r.s.Servers = append(r.s.Servers, Server{Name: name, Origin: Origin{File: file, Key: name, Layer: l}, Command: c.Command,
			Args: c.Args, Env: c.Env, Type: t, URL: c.URL, Headers: c.Headers})
	}
}

func (r reader) codexServers(file string, l Layer, m map[string]codexServer) {
	for _, name := range sortedKeys(m) {
		c := m[name]
		t := "stdio"
		if c.URL != "" {
			t = "http"
		}
		h := c.HTTPHeaders
		if c.BearerToken != "" { // a literal token: translated like a literal Authorization header
			if h == nil {
				h = map[string]string{}
			}
			h["Authorization"] = "Bearer " + c.BearerToken
		}
		r.s.Servers = append(r.s.Servers, Server{Name: name, Origin: Origin{File: file, Key: name, Layer: l}, Command: c.Command,
			Args: c.Args, Env: c.Env, Type: t, URL: c.URL, Headers: h, BearerEnv: c.BearerEnv, EnvHeaders: c.EnvHTTPHeaders})
	}
}

func (r reader) claudeSettings(fsys fs.FS, name, label string, l Layer) {
	var c claudeSettings
	if !r.load(fsys, name, label, json.Unmarshal, &c) {
		return
	}
	r.claudeServers(label, l, c.MCPServers)
	st := r.settings(l)
	st.Allow = append(st.Allow, c.Permissions.Allow...)
	st.Deny = append(st.Deny, c.Permissions.Deny...)
	st.Ask = append(st.Ask, c.Permissions.Ask...)
	if c.Model != "" {
		setModel(st, "claude-code", c.Model, Origin{File: label, Key: "model", Layer: l})
	}
	for _, k := range sortedKeys(c.Env) {
		if st.Env == nil {
			st.Env = map[string]string{}
		}
		st.Env[k] = c.Env[k]
	}
	r.hooks(label, l, c.Hooks)
}

func (r reader) hooks(label string, l Layer, hooks map[string][]claudeHook) {
	st := r.settings(l)
	for _, ev := range sortedKeys(hooks) {
		for _, h := range hooks[ev] {
			for _, c := range h.Hooks {
				o := Origin{File: label, Key: "hooks." + ev, Layer: l}
				switch {
				case c.Command == render.GuardCommand:
					// hac's own host guard: nothing to import
				case ev == "PreToolUse" && c.Type == "command" && c.Command != "":
					st.Hooks = append(st.Hooks, HookCmd{Event: ev, Matcher: h.Matcher, Command: c.Command, Origin: o})
				default:
					st.Other = append(st.Other, Note{Origin: o, Text: fmt.Sprintf("хук %s (%s) не переносится: в харнессе есть только pre_tool", ev, label)})
				}
			}
		}
	}
}

// setModel keeps the first model seen: sources are read from the most specific (project) to the user's own.
func setModel(st *Settings, agent, model string, o Origin) {
	if _, ok := st.Model[agent]; ok {
		return
	}
	if st.Model == nil {
		st.Model = map[string]string{}
	}
	st.Model[agent] = model
	if st.Origin == nil {
		st.Origin = map[string]Origin{}
	}
	st.Origin["model."+agent] = o
}

func (r reader) codexConfig(fsys fs.FS, name, label string, l Layer) {
	var c codexConfig
	if !r.load(fsys, name, label, toml.Unmarshal, &c) {
		return
	}
	r.codexServers(label, l, c.MCPServers)
	st := r.settings(l)
	if c.Model != "" {
		setModel(st, "codex", c.Model, Origin{File: label, Key: "model", Layer: l})
	}
	for k, v := range map[string]string{"approval_policy": c.ApprovalPolicy, "sandbox_mode": c.SandboxMode} {
		if v != "" {
			st.Other = append(st.Other, Note{Origin: Origin{File: label, Key: k, Layer: l},
				Text: fmt.Sprintf("%s = %q (%s) не переносится: в песочнице режим задаёт hac", k, v, label)})
		}
	}
	sort.SliceStable(st.Other, func(i, j int) bool { return st.Other[i].Text < st.Other[j].Text })
}

// claudeUser reads ~/.claude.json: its own mcpServers and those of this project only.
func (r reader) claudeUser(home fs.FS, repoPath string) {
	var c struct {
		MCPServers map[string]claudeServer `json:"mcpServers"`
		Projects   map[string]struct {
			MCPServers map[string]claudeServer `json:"mcpServers"`
		} `json:"projects"`
	}
	const label = "~/.claude.json"
	if !r.load(home, ".claude.json", label, json.Unmarshal, &c) {
		return
	}
	r.claudeServers(label, Personal, c.MCPServers)
	want := canonical(repoPath)
	var match string
	for _, k := range sortedKeys(c.Projects) {
		if canonical(k) != want {
			continue
		}
		if match == "" || k == repoPath {
			match = k
		}
	}
	if match != "" {
		r.claudeServers(label, Personal, c.Projects[match].MCPServers)
	}
}

func canonical(p string) string {
	p = filepath.Clean(p)
	if e, err := filepath.EvalSymlinks(p); err == nil {
		return e
	}
	return p
}

// personalFiles lists user-level instructions and skills.
func (r reader) personalFiles(home fs.FS) {
	for _, f := range []struct{ path, agent string }{{".claude/CLAUDE.md", "claude-code"}, {".codex/AGENTS.md", "codex"}} {
		if st, err := fs.Stat(home, f.path); err == nil && !st.IsDir() {
			r.s.Instructions = append(r.s.Instructions, PersonalFile{Path: "~/" + f.path, Kind: "instructions", Agent: f.agent})
		}
	}
	for _, d := range []struct{ dir, agent string }{{".claude/skills", "claude-code"}, {".agents/skills", "codex"}} {
		es, err := fs.ReadDir(home, d.dir)
		if err != nil {
			continue
		}
		for _, e := range es {
			if e.IsDir() {
				if _, err := fs.Stat(home, path.Join(d.dir, e.Name(), "SKILL.md")); err == nil {
					r.s.Instructions = append(r.s.Instructions, PersonalFile{Path: "~/" + path.Join(d.dir, e.Name()), Kind: "skill", Agent: d.agent})
				}
			}
		}
	}
}

// Read collects every source of §5.1. repoPath is the absolute repository path (for ~/.claude.json projects).
func Read(repo, home fs.FS, repoPath string) Sources {
	var s Sources
	r := reader{&s}
	var mcp struct {
		MCPServers map[string]claudeServer `json:"mcpServers"`
	}
	if r.load(repo, ".mcp.json", ".mcp.json", json.Unmarshal, &mcp) {
		r.claudeServers(".mcp.json", Team, mcp.MCPServers)
	}
	r.claudeSettings(repo, ".claude/settings.json", ".claude/settings.json", Team)
	r.codexConfig(repo, ".codex/config.toml", ".codex/config.toml", Team)
	var ch struct {
		Hooks map[string][]claudeHook `json:"hooks"`
	}
	if r.load(repo, ".codex/hooks.json", ".codex/hooks.json", json.Unmarshal, &ch) {
		r.hooks(".codex/hooks.json", Team, ch.Hooks)
	}
	if _, err := fs.Stat(repo, ".codex/rules"); err == nil {
		s.Team.Other = append(s.Team.Other, Note{Origin: Origin{File: ".codex/rules"}, Text: ".codex/rules не переносятся: правила исполнения в песочнице задаёт hac"})
	}
	r.claudeSettings(repo, ".claude/settings.local.json", ".claude/settings.local.json", Personal)
	if home != nil {
		r.claudeUser(home, repoPath)
		r.claudeSettings(home, ".claude/settings.json", "~/.claude/settings.json", Personal)
		r.codexConfig(home, ".codex/config.toml", "~/.codex/config.toml", Personal)
		r.personalFiles(home)
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
