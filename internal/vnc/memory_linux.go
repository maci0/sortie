package vnc

import "golang.org/x/sys/unix"

// memory returns the bytes of this computer, or 0 if they are unknown.
func memory() uint64 {
	var i unix.Sysinfo_t
	if unix.Sysinfo(&i) != nil {
		return 0
	}
	return uint64(i.Totalram) * uint64(i.Unit)
}
