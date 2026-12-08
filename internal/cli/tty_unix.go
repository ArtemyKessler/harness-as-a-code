//go:build unix

package cli

import (
	"os"

	"github.com/ArtemyKessler/harness-as-a-code/internal/incontainer"
)

// isTerminal reports a real terminal; /dev/null is a character device but not a terminal.
func isTerminal(f *os.File) bool { return incontainer.IsTTY(f) }
