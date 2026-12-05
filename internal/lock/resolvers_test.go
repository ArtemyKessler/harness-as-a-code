package lock

import (
	"strings"
	"testing"
)

func TestPickVersion(t *testing.T) {
	vs := []string{"2.0.1", "2.3.0", "3.0.0", "2.4.0-beta"}
	cases := []struct {
		rng, current string
		upgrade      bool
		want         string
	}{
		{"2.x", "", false, "2.3.0"},
		{"2.x", "2.0.1", false, "2.0.1"},
		{"2.x", "2.0.1", true, "2.3.0"},
		{"2.x", "1.9.0", false, "2.3.0"},
	}
	for _, c := range cases {
		got, err := PickVersion(c.rng, vs, c.current, c.upgrade)
		if err != nil || got != c.want {
			t.Errorf("%+v: got %s %v", c, got, err)
		}
	}
	if _, err := PickVersion("99.x", vs, "", false); err == nil || !strings.Contains(err.Error(), "no version satisfies 99.x") {
		t.Errorf("99.x: %v", err)
	}
}

func TestSplitGitRef(t *testing.T) {
	u, r, err := SplitGitRef("git+https://github.com/acme/team-skills@v1.4")
	if err != nil || u != "https://github.com/acme/team-skills" || r != "v1.4" {
		t.Fatalf("%s %s %v", u, r, err)
	}
	u, r, err = SplitGitRef("git+https://h.example/a/b.git@main")
	if err != nil || u != "https://h.example/a/b.git" || r != "main" {
		t.Fatalf("%s %s %v", u, r, err)
	}
	if _, _, err := SplitGitRef("git+https://github.com/acme/x"); err == nil {
		t.Error("missing ref accepted")
	}
	if _, _, err := SplitGitRef("git+ssh://git@h/x@v1"); err == nil || !strings.Contains(err.Error(), "only https") {
		t.Errorf("ssh: %v", err)
	}
}
