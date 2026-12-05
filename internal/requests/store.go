package requests

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ArtemyKessler/harness-as-a-code/internal/render"
)

// Store keeps one JSON file per request in Dir.
type Store struct{ Dir string }

func (s Store) path(id string) string { return filepath.Join(s.Dir, id+".json") }

// Create writes a new pending request; an existing id is an error.
func (s Store) Create(r *Request) error {
	if !ValidID(r.ID) {
		return fmt.Errorf("invalid request id %q", r.ID)
	}
	r.Status, r.Decision = StatusPending, nil
	f, err := os.OpenFile(s.path(r.ID), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(render.JSON(r)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (s Store) read(name string) (*Request, error) {
	b, err := os.ReadFile(filepath.Join(s.Dir, name))
	if err != nil {
		return nil, err
	}
	var r Request
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if r.ID+".json" != name {
		return nil, fmt.Errorf("%s: id %q does not match the file name", name, Sanitize(r.ID))
	}
	return &r, nil
}

// List returns all requests ordered by FiledAt, then ID.
func (s Store) List() ([]*Request, error) {
	ents, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Request
	for _, e := range ents {
		n := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(n, ".json") || !ValidID(strings.TrimSuffix(n, ".json")) {
			continue
		}
		r, err := s.read(n)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].FiledAt.Equal(out[j].FiledAt) {
			return out[i].FiledAt.Before(out[j].FiledAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

var prefixRE = regexp.MustCompile(`^[0-9a-f-]{1,17}$`)

// Load finds the request whose id is or starts with prefix; it must be unambiguous.
func (s Store) Load(prefix string) (*Request, error) {
	if !prefixRE.MatchString(prefix) {
		return nil, fmt.Errorf("invalid request id %q", Sanitize(prefix))
	}
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	var hits []*Request
	for _, r := range all {
		if r.ID == prefix {
			return r, nil
		}
		if strings.HasPrefix(r.ID, prefix) {
			hits = append(hits, r)
		}
	}
	switch len(hits) {
	case 0:
		return nil, fmt.Errorf("no request %s", prefix)
	case 1:
		return hits[0], nil
	}
	ids := make([]string, len(hits))
	for i, r := range hits {
		ids[i] = r.ID
	}
	return nil, fmt.Errorf("ambiguous request id %s: %s", prefix, strings.Join(ids, ", "))
}

// Decide moves a pending request to applied or rejected, atomically.
func (s Store) Decide(id, status string, d Decision) error {
	if status != StatusApplied && status != StatusRejected {
		return fmt.Errorf("invalid decision %q", status)
	}
	if !ValidID(id) {
		return fmt.Errorf("invalid request id %q", Sanitize(id))
	}
	r, err := s.read(id + ".json")
	if err != nil {
		return err
	}
	if r.Status != StatusPending {
		return fmt.Errorf("request %s already %s", id, Sanitize(r.Status))
	}
	r.Status, r.Decision = status, &d
	tmp, err := os.CreateTemp(s.Dir, "."+id+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(render.JSON(r)); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path(id))
}
