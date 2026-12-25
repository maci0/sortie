package vnc

import "golang.org/x/sys/unix"

// memory returns the bytes of this computer, or 0 if they are unknown.
func memory() uint64 {
	n, _ := unix.SysctlUint64("hw.memsize")
	return n
}
