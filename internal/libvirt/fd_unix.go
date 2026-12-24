//go:build unix

package libvirt

import (
	"errors"
	"net"
	"os"
	"syscall"
)

// socketPair returns two connected sockets: one to serve, one to send to a client.
func socketPair() (net.Conn, *os.File, error) {
	syscall.ForkLock.RLock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fds[0])
		syscall.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, os.NewSyscallError("socketpair", err)
	}
	ours, theirs := os.NewFile(uintptr(fds[0]), "graphics"), os.NewFile(uintptr(fds[1]), "graphics")
	conn, err := net.FileConn(ours) // duplicates the descriptor
	ours.Close()
	if err != nil {
		theirs.Close()
		return nil, nil, err
	}
	return conn, theirs, nil
}

// sendFile passes f to the client with the one byte libvirt expects beside it.
func sendFile(conn net.Conn, f *os.File) error {
	u, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("file descriptors need a Unix socket")
	}
	_, _, err := u.WriteMsgUnix([]byte{0}, syscall.UnixRights(int(f.Fd())), nil)
	return err
}
