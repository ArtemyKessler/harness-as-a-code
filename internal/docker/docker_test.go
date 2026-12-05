package docker

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

type fake struct{ out map[string]string }

func (f fake) Run(_ context.Context, _ IO, args ...string) error { return nil }
func (f fake) Output(_ context.Context, args ...string) ([]byte, error) {
	if o, ok := f.out[strings.Join(args, " ")]; ok {
		return []byte(o), nil
	}
	return nil, fmt.Errorf("unexpected %v", args)
}

func TestImageCommand(t *testing.T) {
	f := fake{out: map[string]string{
		"image inspect --format {{json .Config}} a": `{"Entrypoint":["/server"],"Cmd":["stdio","--x"]}`,
		"image inspect --format {{json .Config}} b": `{"Entrypoint":null,"Cmd":["node","index.js"]}`,
		"image inspect --format {{json .Config}} c": `{"Entrypoint":null,"Cmd":null}`,
	}}
	for ref, want := range map[string][]string{"a": {"/server", "stdio", "--x"}, "b": {"node", "index.js"}, "c": nil} {
		got, err := ImageCommand(context.Background(), f, ref)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v %v", ref, got, err)
		}
	}
}

func TestCompose(t *testing.T) {
	got := Compose("p", "/r/.hac/compose.yaml", "up", "-d")
	want := []string{"compose", "-p", "p", "-f", "/r/.hac/compose.yaml", "up", "-d"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}
