package audit

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// DefaultMaxBytes caps one day file (plan 4: 100 MiB).
const DefaultMaxBytes = 100 << 20

// Writer appends records to <Dir>/<yyyy-mm-dd>.jsonl (UTC), one file per day.
type Writer struct {
	Dir      string
	Res      Resource
	MaxBytes int64
	Now      func() time.Time

	mu      sync.Mutex
	dropped map[string]bool
}

// Write stamps the event with the writer's clock and appends it. Past MaxBytes
// one audit.dropped record is written per file and later events are dropped silently.
func (w *Writer) Write(e Event) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now
	if w.Now != nil {
		now = w.Now
	}
	e.Time = now().UTC()
	max := w.MaxBytes
	if max <= 0 {
		max = DefaultMaxBytes
	}
	name := filepath.Join(w.Dir, e.Time.Format("2006-01-02")+".jsonl")
	if w.dropped[name] {
		return nil
	}
	line := e.MarshalOTel(w.Res)
	var size int64
	if fi, err := os.Stat(name); err == nil {
		size = fi.Size()
	}
	if size+int64(len(line)) > max {
		if w.dropped == nil {
			w.dropped = map[string]bool{}
		}
		w.dropped[name] = true
		line = Event{Time: e.Time, Severity: "WARN", Body: "journal size limit reached; further events today are dropped",
			Attributes: map[string]any{"hac.event": Dropped, "hac.source": "harness", "hac.max_bytes": max}}.MarshalOTel(w.Res)
	}
	return appendLine(name, line)
}

// Append writes one record to the end of path (host journal).
func Append(path string, e Event, r Resource) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return appendLine(path, e.MarshalOTel(r))
}

func appendLine(name string, line []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		f.Close()
		return fmt.Errorf("audit: %w", err)
	}
	return f.Close()
}
