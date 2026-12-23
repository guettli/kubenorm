//go:build !linux && !darwin && !windows

package main

import "os"

// pipeBuffered returns 0: the buffered bytes of a pipe are unknown here, so
// an unread pipe is not detected.
func pipeBuffered(*os.File) int {
	return 0
}
