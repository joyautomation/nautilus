//go:build !linux || !(amd64 || arm64)

package main

import "errors"

// kernelBackstop is for Linux on amd64 and arm64.
func kernelBackstop() error { return errors.New("only on Linux, amd64 and arm64") }
