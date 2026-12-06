//go:build e2e

// Plan 4 live checks. The file name sorts after sandbox_test.go so these run on the
// sandbox TestUp brought up (go test runs files in name order).
package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/lock"
	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
)

var (
	mcpSession string
	filedID    string
)

// mcp posts one JSON-RPC message to the harness MCP from inside the agent container.
func mcp(t *testing.T, msg map[string]any) (headers, body string) {
	t.Helper()
	msg["jsonrpc"] = "2.0"
	b, _ := json.Marshal(msg)
	args := []string{"exec", "--", "curl", "-s", "-D", "-", "-X", "POST", "-H", "Content-Type: application/json",
		"-H", "Accept: application/json, text/event-stream"}
	if mcpSession != "" {
		args = append(args, "-H", "Mcp-Session-Id: "+mcpSession)
	}
	code, out, errOut := e.hac(append(args, "--data-binary", string(b), "http://mcp-harness:8080/mcp")...)
	if code != 0 {
		t.Fatalf("curl: %d %s", code, errOut)
	}
	h, body, _ := strings.Cut(strings.ReplaceAll(out, "\r\n", "\n"), "\n\n")
	return h, body
}

func toolText(t *testing.T, body string) (string, bool) {
	t.Helper()
	var resp struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &resp); err != nil || len(resp.Result.Content) == 0 {
		t.Fatalf("tool response %q: %v", body, err)
	}
	return resp.Result.Content[0].Text, resp.Result.IsError
}

func callTool(t *testing.T, name string, args map[string]any) (string, bool) {
	t.Helper()
	_, body := mcp(t, map[string]any{"id": 2, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	return toolText(t, body)
}

// 13. The agent files a change request through the harness MCP; the host sees it with its plan.
func TestHarnessMCPRequestChange(t *testing.T) {
	requireUp(t)
	h, body := mcp(t, map[string]any{"id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "0"}}})
	m := regexp.MustCompile(`(?i)mcp-session-id: *(\S+)`).FindStringSubmatch(h)
	if m == nil || !strings.Contains(body, "hac-harness") {
		t.Fatalf("initialize: %q %q", h, body)
	}
	mcpSession = m[1]

	cur, err := os.ReadFile(filepath.Join(e.repo, "harness.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	proposed := strings.Replace(string(cur), "egress: [allowed.test", "egress: [allowed.test, denied.test", 1)
	args := map[string]any{
		"title": "allow denied.test", "layer": "team",
		"changes": []any{map[string]any{"path": "harness.yaml", "content": proposed}},
		"why":     "the integration test calls denied.test",
		"checklist": map[string]any{"necessary": "no mock", "duration": "temporary", "permissions": "none",
			"network": "denied.test:443", "secrets": "none", "context": "none", "risks": "low", "verification": "curl it"},
		"agent": "e2e", "session": "e2e-1",
	}
	if text, isErr := callTool(t, "request_change", args); !isErr || !strings.Contains(text, "alternatives") {
		t.Fatalf("incomplete request: %v %q", isErr, text)
	}
	args["alternatives"] = []any{"a local stub: the test checks the real endpoint"}
	text, isErr := callTool(t, "request_change", args)
	m = regexp.MustCompile(`filed request (\d{8}-[0-9a-f]{8})`).FindStringSubmatch(text)
	if isErr || m == nil {
		t.Fatalf("full request: %v %q", isErr, text)
	}
	filedID = m[1]
	if code, out, errOut := e.hac("requests"); code != 0 || !strings.Contains(out, filedID) {
		t.Fatalf("hac requests: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := e.hac("requests", "show", filedID); code != 0 || !strings.Contains(out, "+ egress:agent:denied.test") {
		t.Errorf("hac requests show: %d %s %s", code, out, errOut)
	}
}

// 14. The agent cannot write requests or the journal: the host's .hac is not in its clone.
func TestAgentCannotWriteRequests(t *testing.T) {
	requireUp(t)
	if code, _, errOut := e.agent("mkdir -p /workspace/.hac/requests && touch /workspace/.hac/requests/x"); code != 0 {
		t.Fatalf("agent write in its clone: %s", errOut)
	}
	if _, err := os.Stat(filepath.Join(e.repo, ".hac", "requests", "x")); err == nil {
		t.Error("the agent wrote into the host's .hac/requests")
	}
	e.agent("rm -rf /workspace/.hac")
}

// 15. apply makes a branch and leaves the working copy alone; the agent learns the decision.
func TestRequestsApplyTeamLive(t *testing.T) {
	requireUp(t)
	if filedID == "" {
		t.Fatal("no filed request (TestHarnessMCPRequestChange failed)")
	}
	_, before, _ := e.cmd("git", "-C", e.repo, "status", "--porcelain")
	code, out, errOut := e.hac("requests", "apply", filedID)
	if code != 0 || !strings.Contains(out, "branch harness/req-"+filedID+" created") {
		t.Fatalf("apply: %d %q %q", code, out, errOut)
	}
	if _, msg, _ := e.cmd("git", "-C", e.repo, "log", "-1", "--format=%B", "harness/req-"+filedID); !strings.Contains(msg, "Harness-Request: "+filedID) {
		t.Errorf("branch commit: %q", msg)
	}
	if _, after, _ := e.cmd("git", "-C", e.repo, "status", "--porcelain"); after != before {
		t.Errorf("working copy changed:\n%s\n---\n%s", before, after)
	}
	if text, _ := callTool(t, "request_status", map[string]any{"id": filedID}); !strings.Contains(text, "applied") ||
		!strings.Contains(text, "harness/req-"+filedID) {
		t.Errorf("request_status: %q", text)
	}
}

// 16. Tool calls, proxy denials and requests land in the journal.
func TestAuditJournal(t *testing.T) {
	requireUp(t)
	hook := `{"hook_event_name":"PreToolUse","session_id":"e2e-s","tool_name":"Bash","tool_input":{"command":"ls"}}`
	if code, out, errOut := e.hac("exec", "--", "bash", "-c", "echo '"+hook+"' | /usr/local/lib/hac/audit-hook"); code != 0 || errOut != "" {
		t.Fatalf("audit hook: %d %q %q", code, out, errOut)
	}
	e.agent(`exec 3<>/dev/tcp/egress-agent/3128; printf 'CONNECT denied.test:443 HTTP/1.1\r\nHost: denied.test:443\r\n\r\n' >&3; timeout 5 cat <&3 || true`)
	var out string
	for i := 0; i < 20; i++ { // Envoy flushes its file log about once a second
		_, out, _ = e.hac("logs", "--json")
		if strings.Contains(out, `"proxy.denied"`) {
			break
		}
		time.Sleep(time.Second)
	}
	for _, want := range []string{`"hac.event":"tool.call"`, `"hac.source":"sandbox"`, `"hac.agent_session":"e2e-s"`,
		`"proxy.denied"`, `"hac.authority":"denied.test:443"`, `"request.filed"`, `"request.applied"`} {
		if !strings.Contains(out, want) {
			t.Errorf("journal lacks %s:\n%s", want, out)
		}
	}
	_, out, _ = e.hac("logs", "--event", "proxy.denied")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) == 0 || lines[0] == "" {
		t.Fatal("no proxy.denied lines")
	}
	for _, l := range lines {
		if !strings.Contains(l, " proxy proxy.denied ") {
			t.Errorf("filtered line %q", l)
		}
	}
}

// 17. Agent commits carry the agent and the lock hash; other commits do not.
func TestCommitTrailers(t *testing.T) {
	requireUp(t)
	lb, err := os.ReadFile(filepath.Join(e.repo, lock.FileName))
	if err != nil {
		t.Fatal(err)
	}
	var l lock.Lock
	json.Unmarshal(lb, &l)
	sum := sha256.Sum256(lb)
	_, out, errOut := e.agent("HAC_AGENT=claude-code git commit -q --allow-empty -m trailers && git log -1 --format=%B")
	for _, want := range []string{"Harness-Agent: claude-code " + l.Agents["claude-code"].Version, "Harness-Lock: sha256:" + hex.EncodeToString(sum[:])} {
		if !strings.Contains(out, want) {
			t.Errorf("agent commit lacks %q:\n%s%s", want, out, errOut)
		}
	}
	if _, out, _ := e.agent("git commit -q --allow-empty -m plain && git log -1 --format=%B"); strings.Contains(out, "Harness-") {
		t.Errorf("human commit has trailers:\n%s", out)
	}
}

// 18. Envoys run as the host user, so the registry leaf keys stay 0600.
func TestEnvoyRunsAsHostUser(t *testing.T) {
	requireUp(t)
	_, id, _ := e.compose("ps", "-q", "egress-agent")
	_, user, _ := e.cmd("docker", "inspect", "-f", "{{.Config.User}}", strings.TrimSpace(id))
	if strings.TrimSpace(user) != fmt.Sprintf("%d:%d", e.uid, e.uid) {
		t.Errorf("egress-agent user %q", user)
	}
	keys, _ := filepath.Glob(filepath.Join(sandbox.StateDir(filepath.Join(e.home, ".cache"), e.project), "pki", "leaves", "*.key"))
	if len(keys) == 0 {
		t.Fatal("no leaf keys")
	}
	for _, k := range keys {
		if fi, err := os.Stat(k); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", k, err, fi.Mode().Perm())
		}
	}
}
