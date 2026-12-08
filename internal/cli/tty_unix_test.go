//go:build unix

package cli

import (
	"os"
	"testing"
)

// /dev/null is a character device too: hac exec --secrets used -it with it and docker compose run refused.
func TestDevNullIsNotTerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Fatal("/dev/null counted as a terminal")
	}
}
