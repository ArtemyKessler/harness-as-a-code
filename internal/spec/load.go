package spec

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"
)

// LoadError is a parse or validation error located in a declaration file.
type LoadError struct {
	File string
	Line int
	Msg  string
}

func (e *LoadError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Msg)
	}
	return fmt.Sprintf("%s: %s", e.File, e.Msg)
}

// Expanded holds glob-expanded, repository-relative paths.
type Expanded struct {
	Instructions []string
	Skills       []string
}

type LoadResult struct {
	Harness  *Harness
	Expanded Expanded
	Warnings []string
}

var lineRe = regexp.MustCompile(`line (\d+): (.*)`)

// Load reads and strictly validates one declaration layer from fsys (rooted at the repository).
func Load(fsys fs.FS, file string) (*LoadResult, error) {
	data, err := fs.ReadFile(fsys, file)
	if err != nil {
		return nil, &LoadError{File: file, Msg: err.Error()}
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var h Harness
	if err := dec.Decode(&h); err != nil {
		return nil, yamlErr(file, err)
	}
	if h.Version != 1 {
		return nil, &LoadError{File: file, Msg: fmt.Sprintf("unsupported version %d", h.Version)}
	}
	for name := range h.Agents {
		if !slices.Contains(SupportedAgents, name) {
			return nil, &LoadError{File: file, Msg: fmt.Sprintf("agents.%s: unsupported agent", name)}
		}
	}
	res := &LoadResult{Harness: &h}
	bad := func(field, p string) error {
		return &LoadError{File: file, Msg: fmt.Sprintf("%s: %q: path escapes repository", field, p)}
	}
	for _, name := range sortedKeys(h.MCP) {
		m := h.MCP[name]
		if (m.Image == "") == (m.Command == "") {
			return nil, &LoadError{File: file, Msg: fmt.Sprintf("mcp.%s: exactly one of image or command must be set", name)}
		}
		for _, mt := range m.Mounts {
			if !slices.Contains(ValidMounts, mt) {
				return nil, &LoadError{File: file, Msg: fmt.Sprintf("mcp.%s.mounts: %q: want one of %v", name, mt, ValidMounts)}
			}
		}
		if m.Command != "" {
			c, ok := cleanRel(m.Command)
			if !ok {
				return nil, bad("mcp."+name+".command", m.Command)
			}
			if _, err := fs.Stat(fsys, c); err != nil {
				return nil, &LoadError{File: file, Msg: fmt.Sprintf("mcp.%s.command: %s not found", name, c)}
			}
		}
	}
	for i, hr := range h.Hooks.PreTool {
		c, ok := cleanRel(hr.Run)
		if !ok {
			return nil, bad(fmt.Sprintf("hooks.pre_tool[%d].run", i), hr.Run)
		}
		if _, err := fs.Stat(fsys, c); err != nil {
			return nil, &LoadError{File: file, Msg: fmt.Sprintf("hooks.pre_tool[%d].run: %s not found", i, c)}
		}
	}
	if res.Expanded.Instructions, err = expand(fsys, file, "instructions", h.Instructions, &res.Warnings, false); err != nil {
		return nil, err
	}
	if res.Expanded.Skills, err = expand(fsys, file, "skills", h.Skills, &res.Warnings, true); err != nil {
		return nil, err
	}
	return res, nil
}

// IsRemote reports whether a skills entry is a remote reference resolved by hac lock.
func IsRemote(entry string) bool { return strings.HasPrefix(entry, "git+") }

func expand(fsys fs.FS, file, field string, entries []string, warns *[]string, allowRemote bool) ([]string, error) {
	var out []string
	for _, e := range entries {
		if allowRemote && IsRemote(e) {
			out = append(out, e)
			continue
		}
		p, ok := cleanRel(e)
		if !ok {
			return nil, &LoadError{File: file, Msg: fmt.Sprintf("%s: %q: path escapes repository", field, e)}
		}
		if !strings.ContainsAny(p, "*?[{") {
			if _, err := fs.Stat(fsys, p); err != nil {
				return nil, &LoadError{File: file, Msg: fmt.Sprintf("%s: %s not found", field, p)}
			}
			out = append(out, p)
			continue
		}
		matches, err := doublestar.Glob(fsys, p)
		if err != nil {
			return nil, &LoadError{File: file, Msg: fmt.Sprintf("%s: bad pattern %q: %v", field, e, err)}
		}
		if len(matches) == 0 {
			*warns = append(*warns, fmt.Sprintf("%s: %s: %s matches nothing", file, field, p))
		}
		slices.Sort(matches)
		out = append(out, matches...)
	}
	return out, nil
}

// cleanRel normalizes a repository-relative path; ok=false if it is absolute or leaves the repository.
func cleanRel(p string) (string, bool) {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return "", false
	}
	c := path.Clean(p)
	if c == ".." || strings.HasPrefix(c, "../") {
		return "", false
	}
	return c, true
}

func yamlErr(file string, err error) error {
	var te *yaml.TypeError
	msg := err.Error()
	if errors.As(err, &te) && len(te.Errors) > 0 {
		msg = te.Errors[0]
	}
	if m := lineRe.FindStringSubmatch(msg); m != nil {
		n, _ := strconv.Atoi(m[1])
		return &LoadError{File: file, Line: n, Msg: m[2]}
	}
	return &LoadError{File: file, Msg: msg}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
