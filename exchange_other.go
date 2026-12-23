//go:build !linux

package main

// exchangeDirs is not supported outside of Linux, see exchange_linux.go.
func exchangeDirs(_, _ string) error {
	return errExchangeUnsupported
}
