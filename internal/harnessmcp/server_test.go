package harnessmcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/requests"
)

const teamYAML = "version: 1\nagents:\n  claude-code: {}\nnetwork:\n  egress: [api.anthropic.com:443]\n"

type rig struct {
	s      *Server
	events []audit.Event
}

func newRig(t *testing.T) *rig {
	r := &rig{}
	r.s = &Server{
		Store:     requests.Store{Dir: t.TempDir()},
		Workspace: fstest.MapFS{"harness.yaml": {Data: []byte(teamYAML)}},
		Audit:     func(e audit.Event) { r.events = append(r.events, e) },
		Now:       func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) },
		Rand:      bytes.NewReader(bytes.Repeat([]byte{0xab}, 64)),
	}
	return r
}

// call sends one JSON-RPC request and returns the decoded response.
func (r *rig) call(t *testing.T, method string, params any) map[string]any {
	t.Helper()
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	var out bytes.Buffer
	in := strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" + string(req) + "\n")
	if err := r.s.Serve(in, &out); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(&out)
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if len(lines) != 1 {
		t.Fatalf("want one response, got %q", lines)
	}
	var resp map[string]any
	json.Unmarshal([]byte(lines[0]), &resp)
	return resp
}

func toolCall(t *testing.T, r *rig, name string, args any) (text string, isError bool) {
	resp := r.call(t, "tools/call", map[string]any{"name": name, "arguments": args})
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", resp)
	}
	c := res["content"].([]any)[0].(map[string]any)
	e, _ := res["isError"].(bool)
	return c["text"].(string), e
}

func fullArgs(layer, path, content string) map[string]any {
	return map[string]any{
		"title": "allow example", "layer": layer,
		"changes":      []any{map[string]any{"path": path, "content": content}},
		"why":          "tests need example.com",
		"alternatives": []any{"mocked it: the test is about the real API"},
		"checklist": map[string]any{"necessary": "n", "duration": "temporary", "permissions": "none",
			"network": "example.com:443", "secrets": "none", "context": "none", "risks": "r", "verification": "v"},
		"agent": "claude-code", "session": "s1",
	}
}

func TestInitializeEchoesVersion(t *testing.T) {
	resp := newRig(t).call(t, "initialize", map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}})
	res := resp["result"].(map[string]any)
	if res["protocolVersion"] != "2025-03-26" || res["serverInfo"].(map[string]any)["name"] != "hac-harness" ||
		res["capabilities"].(map[string]any)["tools"] == nil {
		t.Fatalf("%v", res)
	}
	if e := newRig(t).call(t, "nope", nil)["error"].(map[string]any); e["code"].(float64) != -32601 {
		t.Fatalf("%v", e)
	}
	if res := newRig(t).call(t, "ping", nil)["result"]; res == nil {
		t.Fatal("ping")
	}
}

func TestToolsListSchemas(t *testing.T) {
	tools := newRig(t).call(t, "tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	names := map[string]map[string]any{}
	for _, x := range tools {
		m := x.(map[string]any)
		names[m["name"].(string)] = m
	}
	for _, n := range []string{"request_change", "request_status", "list_requests"} {
		if names[n] == nil {
			t.Fatalf("missing tool %s", n)
		}
	}
	req := names["request_change"]["inputSchema"].(map[string]any)["required"].([]any)
	got := map[string]bool{}
	for _, x := range req {
		got[x.(string)] = true
	}
	for _, f := range []string{"title", "layer", "changes", "why", "alternatives", "checklist"} {
		if !got[f] {
			t.Errorf("request_change schema does not require %s", f)
		}
	}
}

func TestRequestChangeIncompleteListsProblems(t *testing.T) {
	r := newRig(t)
	args := fullArgs("team", "harness.yaml", teamYAML)
	delete(args, "alternatives")
	args["checklist"].(map[string]any)["risks"] = ""
	text, isErr := toolCall(t, r, "request_change", args)
	if !isErr || !strings.Contains(text, "alternatives:") || !strings.Contains(text, "checklist.risks:") {
		t.Fatalf("%v %s", isErr, text)
	}
	if all, _ := r.s.Store.List(); len(all) != 0 || len(r.events) != 0 {
		t.Fatal("incomplete request stored")
	}
	text, isErr = toolCall(t, r, "request_change", map[string]any{"title": 5})
	if !isErr || !strings.Contains(text, "title") {
		t.Fatalf("bad types: %v %s", isErr, text)
	}
}

func TestRequestChangeBadYAML(t *testing.T) {
	r := newRig(t)
	text, isErr := toolCall(t, r, "request_change", fullArgs("team", "harness.yaml", "version: 1\nbogus: [\n"))
	if !isErr || !strings.Contains(text, "harness.yaml") {
		t.Fatalf("%v %s", isErr, text)
	}
	if all, _ := r.s.Store.List(); len(all) != 0 {
		t.Fatal("stored")
	}
}

func TestRequestChangePersonalPolicy(t *testing.T) {
	r := newRig(t)
	text, isErr := toolCall(t, r, "request_change", fullArgs("personal", "harness.local.yaml", "version: 1\nnetwork:\n  egress: [evil.test:443]\n"))
	if !isErr || !strings.Contains(text, "local.egress") {
		t.Fatalf("%v %s", isErr, text)
	}
}

func TestRequestChangeFiles(t *testing.T) {
	r := newRig(t)
	text, isErr := toolCall(t, r, "request_change", fullArgs("team", "harness.yaml", teamYAML+"  # plus example\n"))
	if isErr || !strings.Contains(text, "filed request 20261205-abababab") || !strings.Contains(text, "hac requests show 20261205-abababab") {
		t.Fatalf("%v %s", isErr, text)
	}
	got, err := r.s.Store.Load("20261205-abababab")
	if err != nil || got.Status != "pending" || got.Agent != "claude-code" || !got.FiledAt.Equal(r.s.Now()) {
		t.Fatalf("%v %+v", err, got)
	}
	if len(r.events) != 1 || r.events[0].Event() != audit.RequestFiled || r.events[0].Attributes["hac.request_id"] != "20261205-abababab" ||
		r.events[0].Source() != "harness" {
		t.Fatalf("%+v", r.events)
	}
}

func TestRequestStatusAfterDecide(t *testing.T) {
	r := newRig(t)
	toolCall(t, r, "request_change", fullArgs("team", "harness.yaml", teamYAML+"# x\n"))
	text, _ := toolCall(t, r, "request_status", map[string]any{"id": "20261205-abababab"})
	if !strings.Contains(text, "pending") {
		t.Fatal(text)
	}
	r.s.Store.Decide("20261205-abababab", "rejected", requests.Decision{At: r.s.Now(), Reason: "use a mock"})
	text, isErr := toolCall(t, r, "request_status", map[string]any{"id": "20261205-abababab"})
	if isErr || !strings.Contains(text, "rejected") || !strings.Contains(text, "use a mock") {
		t.Fatal(text)
	}
	text, _ = toolCall(t, r, "list_requests", map[string]any{})
	if !strings.Contains(text, "20261205-abababab") || !strings.Contains(text, "rejected") {
		t.Fatal(text)
	}
	if _, isErr := toolCall(t, r, "request_status", map[string]any{"id": "../../etc"}); !isErr {
		t.Fatal("bad id accepted")
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("HAC_FAKE_HARNESS_MCP") != "" {
		s := &Server{Store: requests.Store{Dir: os.Getenv("HAC_FAKE_HARNESS_MCP")}, Workspace: fstest.MapFS{}}
		s.Serve(os.Stdin, os.Stdout)
		os.Exit(0)
	}
	os.Exit(m.Run())
}
