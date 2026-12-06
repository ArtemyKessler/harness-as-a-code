package incontainer

import (
	"reflect"
	"testing"
)

func TestWorkspaceVolumes(t *testing.T) {
	t.Setenv(VolumesEnv, "/workspace/node_modules:/home/agent/.cache:/workspace/web/node_modules")
	if got := WorkspaceVolumes(); !reflect.DeepEqual(got, []string{"node_modules", "web/node_modules"}) {
		t.Fatal(got)
	}
}
