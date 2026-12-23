package cli

import "syscall"

// nomadProcAttr makes the kernel stop Nomad when its supervisor is killed. Nothing else could:
// only the supervisor accepts stop requests.
func nomadProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}
