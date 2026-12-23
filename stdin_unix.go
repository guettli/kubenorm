//go:build linux || darwin

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// pipeBuffered returns the number of bytes buffered in the pipe f, or 0 if
// that is unknown. SyscallConn, unlike Fd, leaves the blocking mode of the
// (shared) file descriptor alone.
func pipeBuffered(f *os.File) int {
	rc, err := f.SyscallConn()
	if err != nil {
		return 0
	}

	n := 0

	// A variable of its own: rc.Control's nil error must not overwrite
	// the error of the ioctl.
	var ioctlErr error

	err = rc.Control(func(fd uintptr) {
		n, ioctlErr = unix.IoctlGetInt(int(fd), fionread)
	})
	if err != nil || ioctlErr != nil {
		return 0
	}

	return n
}
