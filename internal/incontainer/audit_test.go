package incontainer

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
)

func TestAuditHookPreToolUse(t *testing.T) {
	t.Setenv("HAC_AGENT", "claude-code")
	t.Setenv("HAC_SESSION", "0123456789abcdef")
	var got []audit.Event
	in := `{"hook_event_name":"PreToolUse","session_id":"s-1","tool_name":"Bash","tool_input":{"command":"` + strings.Repeat("x", 5000) + `"}}`
	var errb strings.Builder
	if code := AuditHook(strings.NewReader(in), &errb, func(e audit.Event) error { got = append(got, e); return nil }); code != 0 {
		t.Fatal(code)
	}
	if len(got) != 1 {
		t.Fatalf("%d events", len(got))
	}
	a := got[0].Attributes
	if got[0].Event() != audit.ToolCall || a["hac.tool"] != "Bash" || a["hac.agent_session"] != "s-1" ||
		a["hac.agent"] != "claude-code" || a["hac.session"] != "0123456789abcdef" || a["hac.truncated"] != true ||
		len(a["hac.tool_input"].(string)) != audit.MaxToolInputBytes || errb.Len() != 0 {
		t.Fatalf("%+v %s", got[0], errb.String())
	}
}

func TestAuditHookSessionEnd(t *testing.T) {
	var got []audit.Event
	AuditHook(strings.NewReader(`{"hook_event_name":"SessionEnd","session_id":"s-1","reason":"exit"}`), io.Discard,
		func(e audit.Event) error { got = append(got, e); return nil })
	if len(got) != 1 || got[0].Event() != audit.SessionEnd {
		t.Fatalf("%+v", got)
	}
}

func TestAuditHookFailOpen(t *testing.T) {
	var errb strings.Builder
	code := AuditHook(strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{}}`), &errb,
		func(audit.Event) error { return errors.New("connection refused") })
	if code != 0 || strings.Count(errb.String(), "\n") != 1 || !strings.HasPrefix(errb.String(), "hac: audit unavailable: ") {
		t.Fatalf("code %d: %q", code, errb.String())
	}
}

func TestAuditHookGarbageInput(t *testing.T) {
	called := false
	if code := AuditHook(strings.NewReader("not json"), io.Discard, func(audit.Event) error { called = true; return nil }); code != 0 || called {
		t.Fatalf("code %d called %v", code, called)
	}
}

func TestPostSendsEvent(t *testing.T) {
	var body string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.WriteHeader(204)
	}))
	defer s.Close()
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1") // the journal is never reached through the egress proxy
	e := audit.Event{Body: "Bash", Attributes: map[string]any{"hac.event": "tool.call", "hac.source": "x", "hac.tool": "Bash"}}
	if err := Post(s.URL, e, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `"event":"tool.call"`) || !strings.Contains(body, `"hac.tool":"Bash"`) || strings.Contains(body, "hac.source") {
		t.Fatal(body)
	}
	if err := Post(s.URL+"/missing", e, time.Second); err != nil {
		t.Fatal("204 server answers every path")
	}
	if err := Post("", e, time.Second); err == nil {
		t.Fatal("empty url accepted")
	}
}

func TestProtectPathsPostsDenied(t *testing.T) {
	var got []audit.Event
	code := ProtectPaths(strings.NewReader(fileInput("Write", "/workspace/harness.yaml")), io.Discard,
		func(e audit.Event) error { got = append(got, e); return errors.New("down") })
	if code != 2 || len(got) != 1 || got[0].Event() != audit.ToolDenied || got[0].Attributes["hac.path"] != "harness.yaml" ||
		got[0].Attributes["hac.tool"] != "Write" {
		t.Fatalf("code %d %+v", code, got)
	}
}
