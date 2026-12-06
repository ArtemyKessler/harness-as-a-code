package incontainer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
)

// AuditTimeout bounds every journal post: auditing never stalls the agent.
const AuditTimeout = 2 * time.Second

// Post sends one event to the harness service's /audit endpoint, never through a proxy.
func Post(url string, e audit.Event, timeout time.Duration) error {
	if url == "" {
		return errors.New("HAC_AUDIT_URL is not set")
	}
	attrs := map[string]any{}
	for k, v := range e.Attributes {
		if k != "hac.event" && k != "hac.source" {
			attrs[k] = v
		}
	}
	b, err := json.Marshal(map[string]any{"event": e.Event(), "body": e.Body, "attributes": attrs})
	if err != nil {
		return err
	}
	c := &http.Client{Timeout: timeout, Transport: &http.Transport{Proxy: nil}}
	resp, err := c.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	return nil
}

// Poster posts to url with AuditTimeout.
func Poster(url string) func(audit.Event) error {
	return func(e audit.Event) error { return Post(url, e, AuditTimeout) }
}

func event(name, body string, attrs map[string]any) audit.Event {
	attrs["hac.event"] = name
	return audit.Event{Severity: "INFO", Body: body, Attributes: attrs}
}

// AuditHook is the PreToolUse/SessionEnd hook that journals tool calls. It always
// returns 0: a journal that is down must not stop the agent (fail-open).
func AuditHook(stdin io.Reader, stderr io.Writer, post func(audit.Event) error) int {
	var in struct {
		Event     string          `json:"hook_event_name"`
		SessionID string          `json:"session_id"`
		ToolName  string          `json:"tool_name"`
		ToolInput json.RawMessage `json:"tool_input"`
	}
	if err := json.NewDecoder(io.LimitReader(stdin, 1<<20)).Decode(&in); err != nil {
		return 0
	}
	attrs := map[string]any{"hac.agent_session": in.SessionID, "hac.agent": os.Getenv("HAC_AGENT"), "hac.session": os.Getenv("HAC_SESSION")}
	var e audit.Event
	switch {
	case in.Event == "SessionEnd":
		e = event(audit.SessionEnd, "session ended", attrs)
	case in.Event == "PreToolUse" || (in.Event == "" && in.ToolName != ""):
		attrs["hac.tool"], attrs["hac.tool_input"] = in.ToolName, string(in.ToolInput)
		audit.TruncateToolInput(attrs)
		e = event(audit.ToolCall, in.ToolName, attrs)
	default:
		return 0
	}
	if err := post(e); err != nil {
		fmt.Fprintln(stderr, "hac: audit unavailable:", strings.ReplaceAll(err.Error(), "\n", " "))
	}
	return 0
}

// agentVersion finds agent's version in HAC_AGENTS ("claude-code@2.1.0,codex@0.80.0").
func agentVersion(agents, agent string) string {
	for _, p := range strings.Split(agents, ",") {
		if a, v, ok := strings.Cut(p, "@"); ok && a == agent {
			return v
		}
	}
	return ""
}
