package harnessmcp

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/policy"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
	"github.com/ArtemyKessler/harness-as-a-code/internal/version"
)

// Server is the stdio MCP server behind the harness service.
type Server struct {
	Store     requests.Store
	Workspace fs.FS // the repository, read-only
	Audit     func(audit.Event)
	Now       func() time.Time
	Rand      io.Reader
}

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

const maxLine = 4 << 20

// Serve answers newline-delimited JSON-RPC 2.0 requests until stdin closes.
func (s *Server) Serve(stdin io.Reader, stdout io.Writer) error {
	sc := bufio.NewScanner(stdin)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	enc := json.NewEncoder(stdout)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			enc.Encode(map[string]any{"jsonrpc": "2.0", "id": nil, "error": rpcError{-32700, "parse error"}})
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue // notification
		}
		result, rerr := s.handle(req)
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rerr != nil {
			resp["error"] = rerr
		} else {
			resp["result"] = result
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (s *Server) handle(req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		return map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "hac-harness", "version": version.Version},
			"instructions":    "File harness change requests with request_change; a human decides with hac requests.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		switch p.Name {
		case "request_change":
			return s.requestChange(p.Arguments), nil
		case "request_status":
			return s.requestStatus(p.Arguments), nil
		case "list_requests":
			return s.listRequests(), nil
		}
		return nil, &rpcError{-32602, "unknown tool " + requests.Sanitize(p.Name)}
	}
	return nil, &rpcError{-32601, "method not found"}
}

func text(t string, isErr bool) map[string]any {
	r := map[string]any{"content": []any{map[string]any{"type": "text", "text": t}}}
	if isErr {
		r["isError"] = true
	}
	return r
}

type changeArgs struct {
	Title        string                `json:"title"`
	Layer        requests.Layer        `json:"layer"`
	Changes      []requests.ChangeSpec `json:"changes"`
	Why          string                `json:"why"`
	Alternatives []string              `json:"alternatives"`
	Checklist    requests.Checklist    `json:"checklist"`
	Agent        string                `json:"agent"`
	Session      string                `json:"session"`
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Server) requestChange(raw json.RawMessage) map[string]any {
	var a changeArgs
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return text("request not filed: invalid arguments: "+err.Error(), true)
	}
	r := &requests.Request{Title: a.Title, Layer: a.Layer, Changes: a.Changes, Why: a.Why,
		Alternatives: a.Alternatives, Checklist: a.Checklist, Agent: a.Agent, Session: a.Session, FiledAt: s.now().UTC()}
	problems := r.Validate()
	if len(problems) == 0 {
		problems = s.checkDeclaration(r)
	}
	if len(problems) > 0 {
		return text("request not filed; fix every problem and call request_change again:\n- "+strings.Join(problems, "\n- "), true)
	}
	rnd := s.Rand
	if rnd == nil {
		rnd = rand.Reader
	}
	var err error
	for i := 0; i < 3; i++ {
		if r.ID, err = requests.NewID(r.FiledAt, rnd); err != nil {
			break
		}
		if err = s.Store.Create(r); err == nil {
			break
		}
	}
	if err != nil {
		return text("request not filed: "+err.Error(), true)
	}
	if s.Audit != nil {
		s.Audit(audit.Event{Severity: "INFO", Body: "harness change request filed",
			Attributes: map[string]any{"hac.event": audit.RequestFiled, "hac.source": "harness",
				"hac.request_id": r.ID, "hac.layer": string(r.Layer), "hac.title": r.Title,
				"hac.agent": r.Agent, "hac.session": r.Session}})
	}
	return text(fmt.Sprintf("filed request %s; a human reviews it with `hac requests show %s`; check later with request_status", r.ID, r.ID), false)
}

// checkDeclaration loads the proposed declaration so the agent learns about
// syntax and policy problems before a human sees the request.
func (s *Server) checkDeclaration(r *requests.Request) []string {
	o := Overlay(s.Workspace, r.Changes)
	if r.Layer == requests.Team {
		if _, err := spec.Load(o, "harness.yaml"); err != nil {
			return []string{"proposed declaration: " + err.Error()}
		}
		return nil
	}
	_, vs, err := policy.Resolve(o)
	if err != nil {
		return []string{"proposed declaration: " + err.Error()}
	}
	var p []string
	for _, v := range vs {
		p = append(p, "policy: "+v.String())
	}
	return p
}

func (s *Server) requestStatus(raw json.RawMessage) map[string]any {
	var a struct {
		ID string `json:"id"`
	}
	json.Unmarshal(raw, &a)
	r, err := s.Store.Load(a.ID)
	if err != nil {
		return text(err.Error(), true)
	}
	t := fmt.Sprintf("request %s (%s): %s", r.ID, r.Title, r.Status)
	if d := r.Decision; d != nil {
		if d.Reason != "" {
			t += "\nreason: " + d.Reason
		}
		if d.Branch != "" {
			t += "\nbranch: " + d.Branch + " (a human reviews and merges it; the sandbox picks it up after hac up)"
		}
	}
	return text(t, false)
}

func (s *Server) listRequests() map[string]any {
	all, err := s.Store.List()
	if err != nil {
		return text(err.Error(), true)
	}
	if len(all) == 0 {
		return text("no harness change requests", false)
	}
	var b strings.Builder
	for _, r := range all {
		fmt.Fprintf(&b, "%s  %s  %s  %s\n", r.ID, r.Status, r.Layer, r.Title)
	}
	return text(b.String(), false)
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

var tools = []any{
	map[string]any{
		"name": "request_change",
		"description": "Ask a human to change the harness (permissions, network, MCP servers, skills, instructions, hooks, " +
			"harness.yaml, harness/, .claude/, .codex/, AGENTS.md, CLAUDE.md). Fill every field; incomplete requests are refused.",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"title", "layer", "changes", "why", "alternatives", "checklist"},
			"properties": map[string]any{
				"title": str("one-line summary"),
				"layer": map[string]any{"type": "string", "enum": []string{"team", "personal"},
					"description": "team: shared harness (harness.yaml, harness/, agent configs); personal: harness.local.yaml only"},
				"changes": map[string]any{"type": "array", "minItems": 1, "maxItems": requests.MaxFiles,
					"description": "proposed files: whole new content per path, or delete",
					"items": map[string]any{"type": "object", "required": []string{"path"},
						"properties": map[string]any{"path": str("repository-relative path"),
							"content": str("the complete new file content"), "delete": map[string]any{"type": "boolean"}}}},
				"why":          str("which task is blocked and why"),
				"alternatives": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "string"}, "description": "what you tried without changing the harness"},
				"checklist": map[string]any{"type": "object",
					"required": []string{"necessary", "duration", "permissions", "network", "secrets", "context", "risks", "verification"},
					"properties": map[string]any{
						"necessary":   str("why the work cannot be done without the change"),
						"duration":    map[string]any{"type": "string", "enum": []string{"temporary", "permanent"}},
						"permissions": str("effect on permissions, or none"), "network": str("effect on network access, or none"),
						"secrets": str("effect on secrets, or none"), "context": str("effect on agent context, or none"),
						"risks": str("what could go wrong"), "verification": str("how to check it works and breaks nothing"),
					}},
				"agent":   str("your agent name"),
				"session": str("your session id"),
			},
		},
	},
	map[string]any{"name": "request_status", "description": "Status of a change request and the human's decision",
		"inputSchema": map[string]any{"type": "object", "required": []string{"id"}, "properties": map[string]any{"id": str("request id")}}},
	map[string]any{"name": "list_requests", "description": "All change requests of this worktree with their status",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
}
