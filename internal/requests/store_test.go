package requests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func file(t *testing.T, s Store, id string, at time.Time) *Request {
	t.Helper()
	r := completeRequest()
	r.ID, r.FiledAt = id, at
	if err := s.Create(r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestStoreCreateListLoad(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	file(t, s, "20261205-bbbb0000", t0.Add(time.Hour))
	file(t, s, "20261205-aaaa0000", t0)
	file(t, s, "20261205-aaaa1111", t0.Add(2*time.Hour))
	os.WriteFile(filepath.Join(s.Dir, "notes.txt"), []byte("x"), 0o644)

	all, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].ID != "20261205-aaaa0000" || all[2].ID != "20261205-aaaa1111" {
		t.Fatalf("order: %v %v %v", all[0].ID, all[1].ID, all[2].ID)
	}
	if all[0].Status != "pending" {
		t.Fatalf("status %q", all[0].Status)
	}
	r, err := s.Load("20261205-b")
	if err != nil || r.ID != "20261205-bbbb0000" || r.Why == "" {
		t.Fatalf("load: %v %+v", err, r)
	}
	if _, err := s.Load("20261205-aaaa"); err == nil || !strings.Contains(err.Error(), "ambiguous") ||
		!strings.Contains(err.Error(), "20261205-aaaa1111") {
		t.Fatalf("ambiguous: %v", err)
	}
	if _, err := s.Load("2027"); err == nil || !strings.Contains(err.Error(), "no request") {
		t.Fatalf("missing: %v", err)
	}
	if _, err := s.Load("../x"); err == nil {
		t.Fatal("traversal accepted")
	}
	os.WriteFile(filepath.Join(s.Dir, "20261205-cccc0000.json"), []byte("{"), 0o644)
	if _, err := s.List(); err == nil || !strings.Contains(err.Error(), "20261205-cccc0000.json") {
		t.Fatalf("broken: %v", err)
	}
}

func TestStoreCreateExcl(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	file(t, s, "20261205-aaaa0000", time.Now())
	r := completeRequest()
	r.ID = "20261205-aaaa0000"
	if err := s.Create(r); err == nil {
		t.Fatal("duplicate id accepted")
	}
	r.ID = "../evil"
	if err := s.Create(r); err == nil {
		t.Fatal("bad id accepted")
	}
}

func TestStoreDecideOnce(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	file(t, s, "20261205-aaaa0000", time.Now())
	d := Decision{At: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), By: "artemii", Branch: "harness/req-20261205-aaaa0000"}
	if err := s.Decide("20261205-aaaa0000", "applied", d); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Load("20261205-aaaa0000")
	if r.Status != "applied" || r.Decision == nil || r.Decision.Branch != d.Branch || r.Why == "" {
		t.Fatalf("%+v", r)
	}
	if err := s.Decide("20261205-aaaa0000", "rejected", d); err == nil || !strings.Contains(err.Error(), "already applied") {
		t.Fatalf("second: %v", err)
	}
	if err := s.Decide("20261205-aaaa0000", "pending", d); err == nil {
		t.Fatal("bad status accepted")
	}
	if m, _ := filepath.Glob(filepath.Join(s.Dir, "*.tmp*")); len(m) != 0 {
		t.Fatalf("tmp left: %v", m)
	}
}
