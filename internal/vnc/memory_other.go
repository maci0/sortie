//go:build !linux && !darwin

package vnc

// memory returns the bytes of this computer, or 0 if they are unknown.
func memory() uint64 { return 0 }
