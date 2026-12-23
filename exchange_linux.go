//go:build linux

package main

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// exchangeDirs swaps the paths a and b atomically with renameat2
// RENAME_EXCHANGE. A file system without support (EINVAL) or an old kernel
// (ENOSYS) returns errExchangeUnsupported.
func exchangeDirs(a, b string) error {
	err := unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) {
		return errExchangeUnsupported
	}

	if err != nil {
		return fmt.Errorf("renameat2 %s %s: %w", a, b, err)
	}

	return nil
}
