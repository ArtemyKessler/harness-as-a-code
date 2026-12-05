package sandbox

import (
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"testing/fstest"
	"time"
)

var t0 = time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)

func cert(t *testing.T, b []byte) *x509.Certificate {
	t.Helper()
	blk, _ := pem.Decode(b)
	if blk == nil {
		t.Fatal("no PEM")
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPKIChain(t *testing.T) {
	p, err := NewPKI(rand.Reader, t0, "hac-x-1", []string{"registry.npmjs.org", "pypi.org"})
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert(t, p.CACert))
	leaf := cert(t, p.Leaves["pypi.org"].Cert)
	opts := x509.VerifyOptions{Roots: roots, DNSName: "pypi.org", CurrentTime: t0.Add(time.Hour)}
	if _, err := leaf.Verify(opts); err != nil {
		t.Fatal(err)
	}
	opts.DNSName = "registry.npmjs.org"
	if _, err := leaf.Verify(opts); err == nil {
		t.Fatal("leaf for pypi.org must not cover registry.npmjs.org")
	}
	opts.DNSName, opts.CurrentTime = "pypi.org", t0.Add(100*24*time.Hour)
	if _, err := leaf.Verify(opts); err == nil {
		t.Fatal("leaf must expire within 90 days")
	}
	ca := cert(t, p.CACert)
	if !ca.IsCA || !ca.MaxPathLenZero || ca.Subject.CommonName != "hac sandbox CA hac-x-1" {
		t.Fatalf("bad CA: %+v", ca.Subject)
	}
}

func TestPKIValidity(t *testing.T) {
	p, _ := NewPKI(rand.Reader, t0, "p", []string{"a.org"})
	ca, leaf := cert(t, p.CACert), cert(t, p.Leaves["a.org"].Cert)
	if !ca.NotAfter.Equal(t0.AddDate(1, 0, 0)) || !leaf.NotAfter.Equal(t0.AddDate(0, 0, 90)) {
		t.Fatalf("ca %v leaf %v", ca.NotAfter, leaf.NotAfter)
	}
	if ca.NotBefore.After(t0) || leaf.NotBefore.After(t0) {
		t.Fatal("NotBefore after now")
	}
}

func TestPKICovers(t *testing.T) {
	p, _ := NewPKI(rand.Reader, t0, "p", []string{"a.org", "b.org"})
	if !p.Covers([]string{"a.org"}, t0) {
		t.Fatal("should cover subset")
	}
	if p.Covers([]string{"a.org", "c.org"}, t0) {
		t.Fatal("new host")
	}
	if p.Covers([]string{"a.org"}, t0.AddDate(0, 0, 61)) {
		t.Fatal("leaf expires in <30 days")
	}
}

func TestPKIFilesRoundTrip(t *testing.T) {
	p, _ := NewPKI(rand.Reader, t0, "p", []string{"a.org"})
	fsys := fstest.MapFS{}
	for name, b := range p.Files() {
		fsys["pki/"+name] = &fstest.MapFile{Data: b}
	}
	if _, ok := p.Files()["leaves/a.org.crt"]; !ok {
		t.Fatalf("files: %v", keysOf(p.Files()))
	}
	q, err := LoadPKI(fsys, "pki")
	if err != nil || !q.Covers([]string{"a.org"}, t0) || string(q.CAKey) != string(p.CAKey) {
		t.Fatalf("load: %v", err)
	}
	if _, err := LoadPKI(fstest.MapFS{}, "pki"); err == nil {
		t.Fatal("missing dir must fail")
	}
}

func keysOf(mp map[string][]byte) []string {
	var out []string
	for k := range mp {
		out = append(out, k)
	}
	return out
}
