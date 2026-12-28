//go:build !windows

package main

import (
	"os"
	"syscall"
)

// lockFile locks f until it is closed, failing if another process has it.
func lockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
