//go:build linux || darwin

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// pipeBuffered returns the number of bytes buffered in the pipe f, or 0 if
// that is unknown.
func pipeBuffered(f *os.File) int {
	n, err := unix.IoctlGetInt(int(f.Fd()), fionread)
	if err != nil {
		return 0
	}

	return n
}
