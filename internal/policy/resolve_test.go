package policy

import (
	"testing"
	"testing/fstest"
)

func TestResolveLocalLayer(t *testing.T) {
	fsys := fstest.MapFS{
		"harness.yaml":       {Data: []byte("version: 1\nagents:\n  claude-code: {}\n")},
		"harness.local.yaml": {Data: []byte("version: 1\nnetwork:\n  egress: [x.test:443]\n")},
	}
	r, vs, err := Resolve(fsys)
	if err != nil || r == nil || len(vs) == 0 || vs[0].Rule != "local.egress" {
		t.Fatalf("%v %v", err, vs)
	}
	if _, _, err := Resolve(fstest.MapFS{}); err == nil {
		t.Fatal("missing harness.yaml accepted")
	}
}
