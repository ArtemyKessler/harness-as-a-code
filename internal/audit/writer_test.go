package audit

import (
	"bufio"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func lines(t *testing.T, p string) []string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out
}

func ev(name string) Event {
	return Event{Severity: "INFO", Body: name, Attributes: map[string]any{"hac.event": name, "hac.source": "harness"}}
}

func TestWriterDailyFiles(t *testing.T) {
	now := time.Date(2026, 12, 5, 23, 59, 0, 0, time.UTC)
	w := &Writer{Dir: t.TempDir(), Res: res, Now: func() time.Time { return now }}
	if err := w.Write(ev("request.filed")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	w.Write(ev("request.filed"))
	if len(lines(t, filepath.Join(w.Dir, "2026-12-05.jsonl"))) != 1 || len(lines(t, filepath.Join(w.Dir, "2026-12-06.jsonl"))) != 1 {
		t.Fatal("expected one line per day file")
	}
	e, _, err := Parse([]byte(lines(t, filepath.Join(w.Dir, "2026-12-05.jsonl"))[0]))
	if err != nil || !e.Time.Equal(time.Date(2026, 12, 5, 23, 59, 0, 0, time.UTC)) {
		t.Fatalf("time stamped by writer: %v %v", err, e.Time)
	}
}

func TestWriterCapWritesOneDropped(t *testing.T) {
	now := time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)
	w := &Writer{Dir: t.TempDir(), Res: res, MaxBytes: 1024, Now: func() time.Time { return now }}
	for i := 0; i < 100; i++ {
		w.Write(ev("tool.call"))
	}
	ls := lines(t, filepath.Join(w.Dir, "2026-12-05.jsonl"))
	n := 0
	for _, l := range ls {
		if strings.Contains(l, `"audit.dropped"`) {
			n++
		}
	}
	if n != 1 || !strings.Contains(ls[len(ls)-1], `"audit.dropped"`) || len(ls) > 10 {
		t.Fatalf("dropped=%d lines=%d last=%s", n, len(ls), ls[len(ls)-1])
	}
}

func TestAppendHost(t *testing.T) {
	p := filepath.Join(t.TempDir(), "logs", "host.jsonl")
	e := ev("request.rejected")
	e.Time = time.Now()
	if err := Append(p, e, res); err != nil {
		t.Fatal(err)
	}
	Append(p, e, res)
	if len(lines(t, p)) != 2 {
		t.Fatal("append")
	}
}

func handler(t *testing.T) (http.Handler, *Writer) {
	w := &Writer{Dir: t.TempDir(), Res: res, Now: func() time.Time { return time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC) }}
	return Handler(w, SandboxEvents), w
}

func post(h http.Handler, body string) int {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/audit", strings.NewReader(body)))
	return rec.Code
}

func TestHandlerOverridesSource(t *testing.T) {
	h, w := handler(t)
	big := strings.Repeat("x", 5000)
	if c := post(h, `{"event":"tool.call","body":"Bash","attributes":{"hac.source":"host","hac.event":"request.applied","hac.tool_input":"`+big+`"}}`); c != 204 {
		t.Fatalf("code %d", c)
	}
	e, _, err := Parse([]byte(lines(t, filepath.Join(w.Dir, "2026-12-05.jsonl"))[0]))
	if err != nil || e.Attributes["hac.source"] != "sandbox" || e.Event() != "tool.call" ||
		len(e.Attributes["hac.tool_input"].(string)) != 4096 || e.Attributes["hac.truncated"] != true {
		t.Fatalf("%v %+v", err, e.Attributes)
	}
}

func TestHandlerRejectsUnknownEvent(t *testing.T) {
	h, _ := handler(t)
	for _, b := range []string{`{"event":"request.applied"}`, `{"event":"host.bypass"}`, `nope`} {
		if c := post(h, b); c != 400 {
			t.Errorf("%s: code %d", b, c)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/audit", nil))
	if rec.Code != 405 {
		t.Errorf("GET: %d", rec.Code)
	}
}

func TestHandlerTooLarge413(t *testing.T) {
	h, _ := handler(t)
	if c := post(h, `{"event":"tool.call","body":"`+strings.Repeat("x", 17*1024)+`"}`); c != 413 {
		t.Fatalf("code %d", c)
	}
}

func TestHandlerConcurrent(t *testing.T) {
	h, w := handler(t)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			post(h, fmt.Sprintf(`{"event":"tool.call","body":"%d","attributes":{"hac.tool_input":"%s"}}`, i, strings.Repeat("y", 3000)))
		}(i)
	}
	wg.Wait()
	ls := lines(t, filepath.Join(w.Dir, "2026-12-05.jsonl"))
	if len(ls) != 50 {
		t.Fatalf("%d lines", len(ls))
	}
	for _, l := range ls {
		if _, _, err := Parse([]byte(l)); err != nil {
			t.Fatal(err)
		}
	}
}
