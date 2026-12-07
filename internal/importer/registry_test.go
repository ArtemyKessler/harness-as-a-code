package importer

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

type fakeRegistry map[string]string

func (f fakeRegistry) Latest(eco, name string) (string, error) {
	if v, ok := f[eco+":"+name]; ok {
		return v, nil
	}
	return "", errors.New("not found")
}

func TestHTTPRegistryNpmScoped(t *testing.T) {
	var got string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.EscapedPath()
		fmt.Fprint(w, `{"dist-tags":{"latest":"2.4.1"}}`)
	}))
	defer s.Close()
	v, err := HTTPRegistry(s.Client(), s.URL, "").Latest("npm", "@scope/pkg")
	if err != nil || v != "2.4.1" || got != "/@scope%2fpkg" {
		t.Fatalf("v %q err %v path %q", v, err, got)
	}
}

func TestHTTPRegistryPyPI(t *testing.T) {
	var got string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Path
		fmt.Fprint(w, `{"info":{"version":"2025.1.3"}}`)
	}))
	defer s.Close()
	v, err := HTTPRegistry(s.Client(), "", s.URL).Latest("pypi", "mcp-server-fetch")
	if err != nil || v != "2025.1.3" || got != "/mcp-server-fetch/json" {
		t.Fatalf("v %q err %v path %q", v, err, got)
	}
}

func pkgPlaced(pkg string, l Layer) Placed {
	p, _ := spec.ParsePackage(pkg)
	return Placed{Translated: Translated{Name: "s", MCP: spec.MCP{Package: pkg}, WantVersion: p.Spec == ""}, Layer: l}
}

func TestPinVersionsTeamRange(t *testing.T) {
	out, _ := PinVersions([]Placed{pkgPlaced("npm:x", Team), pkgPlaced("pypi:y", Team), pkgPlaced("npm:z@^1", Team)},
		fakeRegistry{"npm:x": "2.4.1", "pypi:y": "2025.1.3"})
	want := []string{"npm:x@^2", "pypi:y>=2025,<2026", "npm:z@^1"}
	for i, p := range out {
		if p.MCP.Package != want[i] || p.WantVersion {
			t.Errorf("%d: %+v", i, p)
		}
		if _, err := spec.ParsePackage(p.MCP.Package); err != nil {
			t.Error(err)
		}
	}
}

func TestPinVersionsPersonalExact(t *testing.T) {
	out, _ := PinVersions([]Placed{pkgPlaced("npm:x", Personal), pkgPlaced("pypi:y", Personal), pkgPlaced("npm:z@^1", Personal)},
		fakeRegistry{"npm:x": "2.4.1", "pypi:y": "2025.1.3", "npm:z": "1.9.0"})
	want := []string{"npm:x@2.4.1", "pypi:y==2025.1.3", "npm:z@1.9.0"}
	for i, p := range out {
		pk, err := spec.ParsePackage(p.MCP.Package)
		if p.MCP.Package != want[i] || err != nil || !pk.Exact() {
			t.Errorf("%d: %+v %v", i, p.MCP, err)
		}
	}
}

func TestPinVersionsOffline(t *testing.T) {
	out, notes := PinVersions([]Placed{pkgPlaced("npm:x", Team), pkgPlaced("npm:y", Personal)}, Offline{})
	if len(out) != 1 || out[0].MCP.Package != "npm:x@*" || len(notes) != 2 {
		t.Fatalf("out %+v notes %+v", out, notes)
	}
}

func TestHostAgentVersions(t *testing.T) {
	run := func(name string, args ...string) ([]byte, error) {
		switch name {
		case "claude":
			return []byte("2.1.337 (Claude Code)\n"), nil
		case "codex":
			return []byte("codex-cli 0.174.0\n"), nil
		}
		return nil, errors.New("no")
	}
	v, notes := HostAgentVersions(run, Offline{})
	if v["claude-code"] != "2.x" || v["codex"] != "0.x" || len(notes) != 0 {
		t.Fatalf("%v %v", v, notes)
	}
	none := func(string, ...string) ([]byte, error) { return nil, errors.New("not found") }
	v, notes = HostAgentVersions(none, fakeRegistry{"npm:@openai/codex": "0.180.0"})
	if v["codex"] != "0.x" || v["claude-code"] != "" || len(notes) != 2 {
		t.Fatalf("%v %v", v, notes)
	}
}
