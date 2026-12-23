//go:build unix && !linux

package cli

import "syscall"

// Only Linux signals a process when its parent dies.
func nomadProcAttr() *syscall.SysProcAttr { return nil }
