package main

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// procPeekNamedPipe is PeekNamedPipe of kernel32, which golang.org/x/sys/windows
// does not wrap. It works on anonymous pipes too, like the one of
// "helm template ... | kubenorm norm".
var procPeekNamedPipe = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekNamedPipe")

// pipeBuffered returns the number of bytes buffered in the pipe f, or 0 if
// that is unknown. PeekNamedPipe without a buffer reads nothing: it only
// returns the number of bytes available.
func pipeBuffered(f *os.File) int {
	if procPeekNamedPipe.Find() != nil {
		return 0
	}

	rc, err := f.SyscallConn()
	if err != nil {
		return 0
	}

	var avail uint32

	ok := false

	err = rc.Control(func(fd uintptr) {
		r, _, _ := procPeekNamedPipe.Call(fd, 0, 0, 0, uintptr(unsafe.Pointer(&avail)), 0)
		ok = r != 0
	})
	if err != nil || !ok {
		return 0
	}

	return int(avail)
}
