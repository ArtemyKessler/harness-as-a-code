// Package mcpbridge serves a stdio MCP server over streamable HTTP at /mcp (plan 1 contract:
// http://mcp-<name>:8080/mcp). Each MCP session runs its own child process, so stdio servers
// that cannot be initialized twice still work across agent restarts.
package mcpbridge

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Config describes the stdio server to bridge.
type Config struct {
	Command        []string
	Env            []string      // appended to the bridge's environment for the child
	MaxSessions    int           // default 4
	RequestTimeout time.Duration // default 10m
}

const backlog = 100

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
}

type session struct {
	id      string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	wmu     sync.Mutex
	mu      sync.Mutex
	pending map[string]chan []byte
	stream  chan []byte // server-initiated messages for GET /mcp
	done    chan struct{}
}

type bridge struct {
	cfg      Config
	mu       sync.Mutex
	sessions map[string]*session
}

// New returns the HTTP handler for /mcp and /healthz.
func New(cfg Config) http.Handler {
	if cfg.MaxSessions == 0 {
		cfg.MaxSessions = 4
	}
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = 10 * time.Minute
	}
	b := &bridge{cfg: cfg, sessions: map[string]*session{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/mcp", b.serve)
	return mux
}

func (b *bridge) serve(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		b.post(w, r)
	case http.MethodGet:
		b.get(w, r)
	case http.MethodDelete:
		s := b.lookup(r)
		if s == nil {
			http.Error(w, "unknown session", http.StatusNotFound)
			return
		}
		s.kill()
		<-s.done
		w.WriteHeader(http.StatusOK)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (b *bridge) lookup(r *http.Request) *session {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessions[r.Header.Get("Mcp-Session-Id")]
}

func (b *bridge) post(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		http.Error(w, "JSON-RPC batches are not supported", http.StatusBadRequest)
		return
	}
	var msg message
	if err := json.Unmarshal(body, &msg); err != nil {
		http.Error(w, "invalid JSON-RPC message", http.StatusBadRequest)
		return
	}
	s := b.lookup(r)
	if s == nil {
		if msg.Method != "initialize" || r.Header.Get("Mcp-Session-Id") != "" {
			http.Error(w, "unknown session", http.StatusNotFound)
			return
		}
		if s, err = b.start(); err != nil {
			code := http.StatusBadGateway
			if errors.Is(err, errFull) {
				code = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), code)
			return
		}
		w.Header().Set("Mcp-Session-Id", s.id)
	}
	if msg.Method == "" || msg.ID == nil { // notification or client response
		if err := s.write(body); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	key := idKey(msg.ID)
	ch := make(chan []byte, 1)
	s.mu.Lock()
	s.pending[key] = ch
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.pending, key); s.mu.Unlock() }()
	if err := s.write(body); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	select {
	case resp := <-ch:
		w.Header().Set("Content-Type", "application/json")
		w.Write(resp)
	case <-s.done:
		http.Error(w, "MCP server exited", http.StatusBadGateway)
	case <-time.After(b.cfg.RequestTimeout):
		http.Error(w, "MCP server did not answer in time", http.StatusGatewayTimeout)
	case <-r.Context().Done():
	}
}

func (b *bridge) get(w http.ResponseWriter, r *http.Request) {
	s := b.lookup(r)
	if s == nil {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	fl.Flush()
	for {
		select {
		case m := <-s.stream:
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", m)
			fl.Flush()
		case <-s.done:
			return
		case <-r.Context().Done():
			return
		}
	}
}

var errFull = errors.New("too many MCP sessions")

func (b *bridge) start() (*session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.sessions) >= b.cfg.MaxSessions {
		return nil, errFull
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	s := &session{id: hex.EncodeToString(raw), pending: map[string]chan []byte{},
		stream: make(chan []byte, backlog), done: make(chan struct{})}
	cmd := exec.Command(b.cfg.Command[0], b.cfg.Command[1:]...)
	cmd.Env = append(os.Environ(), b.cfg.Env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = prefixWriter{prefix: "mcp[" + s.id[:8] + "] "}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start MCP server: %w", err)
	}
	s.cmd, s.stdin = cmd, stdin
	b.sessions[s.id] = s
	go s.read(stdout)
	go func() {
		_ = cmd.Wait()
		b.mu.Lock()
		delete(b.sessions, s.id)
		b.mu.Unlock()
		close(s.done)
	}()
	return s, nil
}

func (s *session) read(stdout io.Reader) {
	rd := bufio.NewReaderSize(stdout, 64<<10)
	for {
		line, err := rd.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 16<<20 {
			log.Printf("mcp[%s]: dropping oversized message", s.id[:8])
		} else if len(line) > 0 {
			s.dispatch(line)
		}
		if err != nil {
			return
		}
	}
}

func (s *session) dispatch(line []byte) {
	var msg message
	if json.Unmarshal(line, &msg) == nil && msg.Method == "" && msg.ID != nil {
		s.mu.Lock()
		ch := s.pending[idKey(msg.ID)]
		s.mu.Unlock()
		if ch != nil {
			ch <- slices.Clone(line)
			return
		}
	}
	select {
	case s.stream <- slices.Clone(line):
	default:
		log.Printf("mcp[%s]: no stream open, dropping server message", s.id[:8])
	}
}

func (s *session) write(b []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.stdin.Write(append(slices.Clone(b), '\n'))
	return err
}

func (s *session) kill() {
	_ = s.stdin.Close()
	pg := -s.cmd.Process.Pid
	_ = syscall.Kill(pg, syscall.SIGTERM)
	go func() {
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
			_ = syscall.Kill(pg, syscall.SIGKILL)
		}
	}()
}

// idKey compacts a JSON-RPC id so 1 and "1" stay distinct and whitespace does not matter.
func idKey(id json.RawMessage) string {
	var buf bytes.Buffer
	if json.Compact(&buf, id) != nil {
		return string(id)
	}
	return buf.String()
}

type prefixWriter struct{ prefix string }

func (p prefixWriter) Write(b []byte) (int, error) {
	for _, l := range strings.SplitAfter(string(b), "\n") {
		if l != "" {
			fmt.Fprint(os.Stderr, p.prefix+l)
		}
	}
	return len(b), nil
}

// SecretsEnv turns each file <NAME> in dir into NAME=<content without trailing newline>.
// A missing dir means no secrets.
func SecretsEnv(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var env []string
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		env = append(env, e.Name()+"="+strings.TrimRight(string(b), "\n"))
	}
	return env, nil
}

