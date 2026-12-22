package main

// fionread is the ioctl that returns the bytes buffered in a pipe:
// FIONREAD = _IOR('f', 127, int), which golang.org/x/sys/unix does not define
// for darwin.
const fionread = 0x4004667f
