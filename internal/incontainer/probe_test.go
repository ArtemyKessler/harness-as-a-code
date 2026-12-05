package incontainer

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProbe(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer bad.Close()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	if err := Probe(ok.URL); err != nil {
		t.Fatal(err)
	}
	if err := Probe(bad.URL); err == nil {
		t.Fatal("500 must fail")
	}
	if err := Probe("tcp://" + addr); err != nil {
		t.Fatal(err)
	}
	l.Close()
	if err := Probe("tcp://" + addr); err == nil {
		t.Fatal("closed port must fail")
	}
	if err := Probe("ftp://x"); err == nil || !strings.Contains(err.Error(), "http:// or tcp://") {
		t.Fatal(err)
	}
}
