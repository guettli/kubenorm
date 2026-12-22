package main

import "golang.org/x/sys/unix"

// fionread is the ioctl that returns the bytes buffered in a pipe (FIONREAD).
const fionread = unix.TIOCINQ
