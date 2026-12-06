package audit

import (
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"
)

// Limits (plan 4, Global Constraints).
const (
	MaxEventBytes     = 16 << 10
	MaxToolInputBytes = 4 << 10
)

// SandboxEvents are the events the sandbox may post to /audit.
var SandboxEvents = map[string]bool{SessionStart: true, SessionEnd: true, ToolCall: true, ToolDenied: true}

type posted struct {
	Event      string         `json:"event"`
	Body       string         `json:"body"`
	Attributes map[string]any `json:"attributes"`
}

// TruncateToolInput cuts hac.tool_input to MaxToolInputBytes and marks hac.truncated.
func TruncateToolInput(attrs map[string]any) {
	if s, ok := attrs["hac.tool_input"].(string); ok && len(s) > MaxToolInputBytes {
		n := MaxToolInputBytes
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		attrs["hac.tool_input"] = s[:n]
		attrs["hac.truncated"] = true
	}
}

// Handler accepts POST /audit from the sandbox. hac.source is always "sandbox".
func Handler(w *Writer, allowed map[string]bool) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(rw, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var p posted
		dec := json.NewDecoder(http.MaxBytesReader(rw, r.Body, MaxEventBytes))
		if err := dec.Decode(&p); err != nil {
			var mb *http.MaxBytesError
			if errors.As(err, &mb) {
				http.Error(rw, "event larger than 16 KiB", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(rw, "bad event: "+err.Error(), http.StatusBadRequest)
			return
		}
		if !allowed[p.Event] {
			http.Error(rw, "event not accepted from the sandbox", http.StatusBadRequest)
			return
		}
		attrs := p.Attributes
		if attrs == nil {
			attrs = map[string]any{}
		}
		attrs["hac.event"], attrs["hac.source"] = p.Event, "sandbox"
		TruncateToolInput(attrs)
		sev := "INFO"
		if p.Event == ToolDenied {
			sev = "WARN"
		}
		if err := w.Write(Event{Severity: sev, Body: p.Body, Attributes: attrs}); err != nil {
			http.Error(rw, "journal unavailable", http.StatusInternalServerError)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	})
}
