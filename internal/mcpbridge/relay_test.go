package mcpbridge

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func relayTo(t *testing.T, upstream http.Handler, headers map[string]string, secrets map[string]string) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	h, err := NewRelay(RelayConfig{Upstream: up.URL + "/mcp", Headers: headers, Secrets: secrets, Transport: http.DefaultTransport})
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func TestRelayAddsHeader(t *testing.T) {
	var got, path string
	s := relayTo(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, path = r.Header.Get("Authorization"), r.URL.RequestURI()
	}), map[string]string{"Authorization": "Bearer ${T}"}, map[string]string{"T": "abc"})
	req, _ := http.NewRequest("POST", s.URL+"/mcp?x=1", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer evil")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got != "Bearer abc" || path != "/mcp?x=1" {
		t.Fatalf("auth %q path %q", got, path)
	}
}

func TestRelayStreamsSSE(t *testing.T) {
	release := make(chan struct{})
	s := relayTo(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: one\n\n")
		w.(http.Flusher).Flush()
		<-release
		fmt.Fprint(w, "data: two\n\n")
	}), nil, nil)
	defer close(release)
	resp, err := http.Get(s.URL + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line := make(chan string, 1)
	go func() {
		l, _ := bufio.NewReader(resp.Body).ReadString('\n')
		line <- l
	}()
	select {
	case l := <-line:
		if l != "data: one\n" {
			t.Fatalf("line %q", l)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first event not streamed")
	}
}

func TestRelayNoCrossHostRedirect(t *testing.T) {
	s := relayTo(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.test/steal", http.StatusTemporaryRedirect)
	}), nil, nil)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Post(s.URL+"/mcp", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTemporaryRedirect || resp.Header.Get("Location") != "https://elsewhere.test/steal" {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestRelayMissingSecret(t *testing.T) {
	_, err := NewRelay(RelayConfig{Upstream: "https://x.test/mcp", Headers: map[string]string{"A": "${T}"}})
	if err == nil || !strings.Contains(err.Error(), "T") {
		t.Fatalf("err = %v", err)
	}
}

func TestRelaySessionHeader(t *testing.T) {
	var in string
	s := relayTo(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in = r.Header.Get("Mcp-Session-Id")
		w.Header().Set("Mcp-Session-Id", "s2")
	}), nil, nil)
	req, _ := http.NewRequest("POST", s.URL+"/mcp", strings.NewReader("{}"))
	req.Header.Set("Mcp-Session-Id", "s1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if in != "s1" || resp.Header.Get("Mcp-Session-Id") != "s2" {
		t.Fatalf("in %q out %q", in, resp.Header.Get("Mcp-Session-Id"))
	}
}

func TestRelayHealthz(t *testing.T) {
	s := relayTo(t, http.NotFoundHandler(), nil, nil)
	resp, err := http.Get(s.URL + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("%v %v", resp, err)
	}
	resp.Body.Close()
	resp, _ = http.Get(s.URL + "/other")
	if resp.StatusCode != 404 {
		t.Fatalf("other path status %d", resp.StatusCode)
	}
	resp.Body.Close()
}

// The agent may use the injected credential only under the upstream's MCP path.
func TestRelayRejectsPathEscape(t *testing.T) {
	hit := false
	s := relayTo(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }),
		map[string]string{"Authorization": "Bearer ${T}"}, map[string]string{"T": "abc"})
	for _, p := range []string{"/mcp/%2e%2e/admin", "/mcp/..%2fadmin", "/mcp/.%2e/admin"} {
		resp, err := http.Get(s.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", p, resp.StatusCode)
		}
	}
	if hit {
		t.Error("an escaping path reached the upstream")
	}
}
