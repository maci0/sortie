package vm

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
)

// openPTY returns a new terminal's two ends.
func openPTY(t *testing.T) (master, tty *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() })
	fd := int(master.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	tty, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tty.Close() })
	return master, tty
}

// onTerminal makes a new terminal this process's stdin, with keyboard as the input typed on it.
func onTerminal(t *testing.T, keyboard io.Reader) (master *os.File) {
	t.Helper()
	master, tty := openPTY(t)
	setVar(t, &os.Stdin, tty)
	pump := newInputPump(keyboard)
	setVar(t, &terminalInput, func() *inputPump { return pump })
	return master
}

// sessionVM connects to a server that hands every session channel to handle.
func sessionVM(t *testing.T, handle func(ssh.NewChannel)) *VM {
	t.Helper()
	conn := serveOnce(t, func(chans <-chan ssh.NewChannel) {
		for nc := range chans {
			handle(nc)
		}
	})
	v, err := handshake(t.Context(), conn, "peer", nil, &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	return v
}

func exit(ch ssh.Channel, status uint32) {
	_, _ = ch.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, status))
	_ = ch.Close()
}

// firstReads closes full once enough was read to fill the channel window and the three buffers of
// 32 KiB on the way to it, so a write is waiting for the peer.
type firstReads struct {
	n    atomic.Int64
	full chan struct{}
}

func (r *firstReads) Read(p []byte) (int, error) {
	const beyondWindow = 2<<20 + 3*32<<10
	if n := r.n.Add(int64(len(p))); n >= beyondWindow && n-int64(len(p)) < beyondWindow {
		close(r.full)
	}
	return len(p), nil
}

// A shell that exits 0 while input is still on its way ended: reconnecting would start another one.
func TestInteractiveExitWithPendingInput(t *testing.T) {
	keys := &firstReads{full: make(chan struct{})}
	onTerminal(t, keys)
	v := sessionVM(t, func(nc ssh.NewChannel) {
		ch, reqs, err := nc.Accept()
		if err != nil {
			return
		}
		for req := range reqs {
			_ = req.Reply(true, nil)
			if req.Type == "exec" {
				select {
				case <-keys.full:
				case <-time.After(10 * time.Second):
				}
				exit(ch, 0)
			}
		}
	})
	if err := v.Interactive(t.Context(), "shell"); err != nil {
		t.Fatalf("exit 0 = %v", err)
	}
}
