package audit

import (
	"flag"
	"os"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite golden files")

var res = Resource{Project: "demo", LockHash: "sha256:aa", LocalHash: ""}

func TestMarshalOTelGolden(t *testing.T) {
	e := Event{Time: time.Date(2026, 12, 5, 10, 0, 0, 5, time.UTC), Severity: "WARN", Body: "denied",
		Attributes: map[string]any{"hac.event": "tool.denied", "hac.source": "sandbox", "hac.path": "harness.yaml"}}
	got := e.MarshalOTel(res)
	if *update {
		os.WriteFile("testdata/event.golden.jsonl", got, 0o644)
	}
	want, _ := os.ReadFile("testdata/event.golden.jsonl")
	if string(got) != string(want) {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestParseRoundTrip(t *testing.T) {
	e := Event{Time: time.Date(2026, 12, 5, 10, 0, 0, 123, time.UTC), Severity: "INFO", Body: "b",
		Attributes: map[string]any{"hac.event": "tool.call", "hac.source": "sandbox", "hac.truncated": true}}
	r := Resource{Project: "p", LockHash: "sha256:1", LocalHash: "sha256:2"}
	ge, gr, err := Parse(e.MarshalOTel(r))
	if err != nil {
		t.Fatal(err)
	}
	if !ge.Time.Equal(e.Time) || ge.Body != "b" || ge.Severity != "INFO" || ge.Attributes["hac.truncated"] != true ||
		ge.Event() != "tool.call" || gr != r {
		t.Fatalf("%+v %+v", ge, gr)
	}
	if _, _, err := Parse([]byte("{not json")); err == nil {
		t.Fatal("garbage parsed")
	}
	if _, _, err := Parse([]byte(`{"body":"x"}`)); err == nil {
		t.Fatal("record without hac.event parsed")
	}
}

func TestNormalizeEnvoyDenied(t *testing.T) {
	line := `{"authority":"denied.test:443","code":403,"flags":"-","method":"CONNECT","service":"agent","start_time":"2026-12-05T10:00:00.000Z","upstream":"-"}`
	e, ok := NormalizeEnvoy([]byte(line), "egress-agent")
	if !ok || e.Event() != "proxy.denied" || e.Severity != "WARN" || e.Attributes["hac.authority"] != "denied.test:443" ||
		e.Attributes["hac.source"] != "proxy" || e.Attributes["hac.service"] != "agent" ||
		!e.Time.Equal(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("%v %+v", ok, e)
	}
}

func TestNormalizeEnvoyAllowed(t *testing.T) {
	line := `{"authority":"api.anthropic.com:443","code":"200","flags":"-","method":"CONNECT","service":"agent","upstream":"1.2.3.4:443"}`
	e, ok := NormalizeEnvoy([]byte(line), "egress-agent")
	if !ok || e.Event() != "proxy.request" || e.Severity != "INFO" || e.Attributes["hac.code"] != "200" {
		t.Fatalf("%v %+v", ok, e)
	}
	if _, ok := NormalizeEnvoy([]byte("[2026] some envoy startup text"), "x"); ok {
		t.Fatal("non-json accepted")
	}
}
