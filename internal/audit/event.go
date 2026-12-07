// Package audit is the session journal: OpenTelemetry-compatible JSON log
// records, one per line (spec §7.5).
package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Resource describes the environment every record belongs to.
type Resource struct{ Project, LockHash, LocalHash string }

// Event is one log record. Attributes always carry hac.event and hac.source.
type Event struct {
	Time       time.Time
	Severity   string
	Body       string
	Attributes map[string]any
}

// Event names (plan 4, Global Constraints).
const (
	SessionStart    = "session.start"
	SessionEnd      = "session.end"
	ToolCall        = "tool.call"
	ToolDenied      = "tool.denied"
	ProxyDenied     = "proxy.denied"
	ProxyRequest    = "proxy.request"
	RequestFiled    = "request.filed"
	RequestApplied  = "request.applied"
	RequestRejected = "request.rejected"
	HostBypass      = "host.bypass"
	Dropped         = "audit.dropped"
	CloneSync       = "clone.sync"
	CloneInit       = "clone.init"
	AgentFetch      = "agent.fetch"
	AuthLogin       = "auth.login"
	AuthLogout      = "auth.logout"
	MCPLogin        = "mcp.login"
	AuthStatus      = "auth.status"
)

// Event returns the hac.event attribute.
func (e Event) Event() string { s, _ := e.Attributes["hac.event"].(string); return s }

// Source returns the hac.source attribute.
func (e Event) Source() string { s, _ := e.Attributes["hac.source"].(string); return s }

type record struct {
	TimeUnixNano string            `json:"timeUnixNano"`
	SeverityText string            `json:"severityText"`
	Body         string            `json:"body"`
	Attributes   map[string]any    `json:"attributes"`
	Resource     map[string]string `json:"resource"`
}

func noneIfEmpty(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// MarshalOTel encodes the event as one JSON line (with trailing newline), keys sorted.
func (e Event) MarshalOTel(r Resource) []byte {
	attrs := e.Attributes
	if attrs == nil {
		attrs = map[string]any{}
	}
	rec := record{
		TimeUnixNano: strconv.FormatInt(e.Time.UnixNano(), 10),
		SeverityText: e.Severity,
		Body:         e.Body,
		Attributes:   attrs,
		Resource: map[string]string{"service.name": "hac", "hac.project": r.Project,
			"hac.lock_hash": noneIfEmpty(r.LockHash), "hac.local_hash": noneIfEmpty(r.LocalHash)},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rec); err != nil {
		// attributes that cannot be encoded are replaced, the record is kept
		rec.Attributes = map[string]any{"hac.event": e.Event(), "hac.source": e.Source(), "hac.encode_error": err.Error()}
		buf.Reset()
		enc.Encode(rec)
	}
	return buf.Bytes()
}

// Parse decodes one record written by MarshalOTel.
func Parse(line []byte) (Event, Resource, error) {
	var rec record
	if err := json.Unmarshal(line, &rec); err != nil {
		return Event{}, Resource{}, err
	}
	e := Event{Severity: rec.SeverityText, Body: rec.Body, Attributes: rec.Attributes}
	if e.Event() == "" {
		return Event{}, Resource{}, errors.New("record without hac.event")
	}
	ns, err := strconv.ParseInt(rec.TimeUnixNano, 10, 64)
	if err != nil {
		return Event{}, Resource{}, fmt.Errorf("timeUnixNano: %w", err)
	}
	e.Time = time.Unix(0, ns).UTC()
	un := func(s string) string {
		if s == "none" {
			return ""
		}
		return s
	}
	return e, Resource{Project: rec.Resource["hac.project"], LockHash: un(rec.Resource["hac.lock_hash"]),
		LocalHash: un(rec.Resource["hac.local_hash"])}, nil
}

// NormalizeEnvoy turns one line of the Envoy JSON access log into a proxy
// event: 403 becomes proxy.denied (WARN), everything else proxy.request.
func NormalizeEnvoy(line []byte, service string) (Event, bool) {
	var l map[string]any
	if err := json.Unmarshal(line, &l); err != nil {
		return Event{}, false
	}
	str := func(k string) string {
		switch v := l[k].(type) {
		case string:
			return v
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
		return ""
	}
	if str("authority") == "" && str("code") == "" {
		return Event{}, false
	}
	svc := str("service")
	if svc == "" {
		svc = service
	}
	e := Event{Severity: "INFO", Attributes: map[string]any{
		"hac.event": ProxyRequest, "hac.source": "proxy", "hac.service": svc,
		"hac.authority": str("authority"), "hac.method": str("method"), "hac.code": str("code"),
		"hac.upstream": str("upstream"), "hac.flags": str("flags"),
	}}
	if t, err := time.Parse(time.RFC3339Nano, str("start_time")); err == nil {
		e.Time = t.UTC()
	}
	if str("code") == "403" {
		e.Severity = "WARN"
		e.Attributes["hac.event"] = ProxyDenied
	}
	e.Body = fmt.Sprintf("%s %s -> %s", str("method"), str("authority"), str("code"))
	return e, true
}
