//go:build unix && !linux

package incontainer

import "golang.org/x/sys/unix"

const ioctlGetTermios = unix.TIOCGETA
