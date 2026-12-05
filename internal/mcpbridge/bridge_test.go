package mcpbridge

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("HAC_FAKE_MCP") == "1" {
		fakeMCP()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeMCP is a stdio MCP server used as the bridge's child process.
func fakeMCP() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	out := json.NewEncoder(os.Stdout)
	for in.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &msg) != nil || msg.ID == nil || msg.Method == "" {
			continue
		}
		reply := func(result any) { out.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}) }
		switch msg.Method {
		case "crash":
			os.Exit(3)
		case "hang":
		case "notify-first":
			out.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/message", "params": map[string]string{"data": "hi"}})
			reply(map[string]any{})
		case "env":
			var p struct{ Name string }
			json.Unmarshal(msg.Params, &p)
			reply(map[string]string{"value": os.Getenv(p.Name)})
		case "pid":
			reply(map[string]int{"pid": os.Getpid()})
		default:
			reply(map[string]any{"method": msg.Method, "params": msg.Params})
		}
	}
}

func newServer(t *testing.T, cfg Config) *httptest.Server {
	t.Helper()
	cfg.Command = []string{os.Args[0], "-test.run=^$"}
	cfg.Env = append(cfg.Env, "HAC_FAKE_MCP=1")
	s := httptest.NewServer(New(cfg))
	t.Cleanup(s.Close)
	return s
}

func post(t *testing.T, s *httptest.Server, session, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", s.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func initialize(t *testing.T, s *httptest.Server) string {
	t.Helper()
	resp, body := post(t, s, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if resp.StatusCode != 200 || !strings.Contains(body, `"method":"initialize"`) {
		t.Fatalf("initialize: %d %s", resp.StatusCode, body)
	}
	id := resp.Header.Get("Mcp-Session-Id")
	if len(id) != 32 {
		t.Fatalf("session id %q", id)
	}
	return id
}

func TestInitializeCreatesSession(t *testing.T) {
	s := newServer(t, Config{})
	a, b := initialize(t, s), initialize(t, s)
	if a == b {
		t.Fatal("sessions must differ")
	}
	resp, body := post(t, s, a, `{"jsonrpc":"2.0","id":"x","method":"echo","params":{"k":1}}`)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" || !strings.Contains(body, `"id":"x"`) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

func TestNoSession404(t *testing.T) {
	s := newServer(t, Config{})
	if resp, _ := post(t, s, "", `{"jsonrpc":"2.0","id":2,"method":"echo"}`); resp.StatusCode != 404 {
		t.Fatal(resp.StatusCode)
	}
}

func TestUnknownSession404(t *testing.T) {
	s := newServer(t, Config{})
	if resp, _ := post(t, s, "deadbeef", `{"jsonrpc":"2.0","id":2,"method":"echo"}`); resp.StatusCode != 404 {
		t.Fatal(resp.StatusCode)
	}
}

func TestNotification202(t *testing.T) {
	s := newServer(t, Config{})
	id := initialize(t, s)
	if resp, _ := post(t, s, id, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); resp.StatusCode != 202 {
		t.Fatal(resp.StatusCode)
	}
}

func TestBatch400(t *testing.T) {
	s := newServer(t, Config{})
	id := initialize(t, s)
	if resp, _ := post(t, s, id, `[{"jsonrpc":"2.0","id":3,"method":"echo"}]`); resp.StatusCode != 400 {
		t.Fatal(resp.StatusCode)
	}
}

func TestConcurrentRequestsRouteByID(t *testing.T) {
	s := newServer(t, Config{})
	sid := initialize(t, s)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		id := fmt.Sprint(i)
		if i%2 == 0 {
			id = fmt.Sprintf("%q", fmt.Sprint(i))
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, body := post(t, s, sid, `{"jsonrpc":"2.0","id":`+id+`,"method":"echo","params":{"n":`+id+`}}`)
			var r struct {
				ID     json.RawMessage
				Result struct{ Params struct{ N json.RawMessage } }
			}
			json.Unmarshal([]byte(body), &r)
			if string(r.ID) != id || string(r.Result.Params.N) != id {
				t.Errorf("request %s got %s", id, body)
			}
		}()
	}
	wg.Wait()
}

func TestServerMessageToSSE(t *testing.T) {
	s := newServer(t, Config{})
	sid := initialize(t, s)
	req, _ := http.NewRequest("GET", s.URL+"/mcp", nil)
	req.Header.Set("Mcp-Session-Id", sid)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("GET: %v %v", err, resp)
	}
	defer resp.Body.Close()
	if r, _ := post(t, s, sid, `{"jsonrpc":"2.0","id":7,"method":"notify-first"}`); r.StatusCode != 200 {
		t.Fatal(r.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	var lines []string
	for sc.Scan() && len(lines) < 2 {
		if sc.Text() != "" {
			lines = append(lines, sc.Text())
		}
	}
	if len(lines) < 2 || lines[0] != "event: message" || !strings.Contains(lines[1], "notifications/message") {
		t.Fatalf("SSE: %v", lines)
	}
}

func TestChildExit502(t *testing.T) {
	s := newServer(t, Config{})
	sid := initialize(t, s)
	if resp, _ := post(t, s, sid, `{"jsonrpc":"2.0","id":9,"method":"crash"}`); resp.StatusCode != 502 {
		t.Fatal(resp.StatusCode)
	}
	time.Sleep(50 * time.Millisecond)
	if resp, _ := post(t, s, sid, `{"jsonrpc":"2.0","id":10,"method":"echo"}`); resp.StatusCode != 404 {
		t.Fatalf("session must be gone, got %d", resp.StatusCode)
	}
}

func TestDeleteKillsChild(t *testing.T) {
	s := newServer(t, Config{})
	sid := initialize(t, s)
	_, body := post(t, s, sid, `{"jsonrpc":"2.0","id":1,"method":"pid"}`)
	var r struct{ Result struct{ Pid int } }
	json.Unmarshal([]byte(body), &r)
	req, _ := http.NewRequest("DELETE", s.URL+"/mcp", nil)
	req.Header.Set("Mcp-Session-Id", sid)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("%v %v", err, resp)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join("/proc", fmt.Sprint(r.Result.Pid))); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child %d still running", r.Result.Pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if resp, _ := post(t, s, sid, `{"jsonrpc":"2.0","id":2,"method":"echo"}`); resp.StatusCode != 404 {
		t.Fatal(resp.StatusCode)
	}
}

func TestMaxSessions503(t *testing.T) {
	s := newServer(t, Config{MaxSessions: 1})
	initialize(t, s)
	if resp, _ := post(t, s, "", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`); resp.StatusCode != 503 {
		t.Fatal(resp.StatusCode)
	}
}

func TestRequestTimeout504(t *testing.T) {
	s := newServer(t, Config{RequestTimeout: 100 * time.Millisecond})
	sid := initialize(t, s)
	if resp, _ := post(t, s, sid, `{"jsonrpc":"2.0","id":5,"method":"hang"}`); resp.StatusCode != 504 {
		t.Fatal(resp.StatusCode)
	}
}

func TestHealthz(t *testing.T) {
	s := newServer(t, Config{})
	resp, err := http.Get(s.URL + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(err, resp)
	}
}

func TestSecretsEnv(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "TOKEN"), []byte("s3cret\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "OTHER"), []byte("x"), 0o600)
	env, err := SecretsEnv(dir)
	if err != nil || strings.Join(env, ",") != "OTHER=x,TOKEN=s3cret" {
		t.Fatalf("%v %v", env, err)
	}
	if env, err := SecretsEnv(filepath.Join(dir, "missing")); err != nil || len(env) != 0 {
		t.Fatal("missing dir means no secrets", env, err)
	}
	s := newServer(t, Config{Env: []string{"TOKEN=s3cret"}})
	sid := initialize(t, s)
	if _, body := post(t, s, sid, `{"jsonrpc":"2.0","id":1,"method":"env","params":{"name":"TOKEN"}}`); !strings.Contains(body, "s3cret") {
		t.Fatal(body)
	}
}
