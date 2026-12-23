package vm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"syscall"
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

// A machine that refuses a request answered it. Only a lost connection may reconnect.
func TestInteractiveRefusalIsNotLost(t *testing.T) {
	for _, step := range []string{"session", "pty-req", "exec"} {
		t.Run(step, func(t *testing.T) {
			quiet, _ := io.Pipe()
			onTerminal(t, quiet)
			v := sessionVM(t, func(nc ssh.NewChannel) {
				if step == "session" {
					_ = nc.Reject(ssh.Prohibited, "no sessions")
					return
				}
				_, reqs, err := nc.Accept()
				if err != nil {
					return
				}
				for req := range reqs {
					_ = req.Reply(req.Type != step, nil)
				}
			})
			err := v.Interactive(t.Context(), "shell")
			if err == nil || errors.Is(err, ErrLost) {
				t.Fatalf("refused %s = %v, want an error other than ErrLost", step, err)
			}
		})
	}
}

func resizePTY(t *testing.T, master *os.File, h, w uint16) {
	t.Helper()
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: h, Col: w}); err != nil {
		t.Error(err)
	}
}

// A resize while the remote terminal is being set up must reach it.
func TestInteractiveForwardsResizeDuringSetup(t *testing.T) {
	quiet, _ := io.Pipe()
	master := onTerminal(t, quiet)
	resizePTY(t, master, 24, 80)
	sizes := make(chan [2]uint32, 8)
	v := sessionVM(t, func(nc ssh.NewChannel) {
		ch, reqs, err := nc.Accept()
		if err != nil {
			return
		}
		started, resized := false, false
		for req := range reqs {
			switch req.Type {
			case "pty-req":
				resizePTY(t, master, 50, 132)
				_ = syscall.Kill(os.Getpid(), syscall.SIGWINCH)
				time.Sleep(50 * time.Millisecond) // the signal arrives before the reply
			case "window-change":
				resized = true
				sizes <- [2]uint32{binary.BigEndian.Uint32(req.Payload[4:]), binary.BigEndian.Uint32(req.Payload)}
			case "exec":
				started = true
				defer time.AfterFunc(5*time.Second, func() { exit(ch, 0) }).Stop()
			}
			_ = req.Reply(true, nil)
			if started && resized {
				exit(ch, 0)
				return
			}
		}
	})
	if err := v.Interactive(t.Context(), "shell"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-sizes:
		if got != [2]uint32{50, 132} {
			t.Errorf("remote size = %v, want 50x132", got)
		}
	default:
		t.Error("the resize never reached the machine")
	}
}

// A Windows console reports its size on the output handle only, so stdin alone gave 80x24 there.
func TestTerminalSizeFallsBackToOutput(t *testing.T) {
	master, tty := openPTY(t)
	resizePTY(t, master, 50, 132)
	noSize, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer noSize.Close()
	defer w.Close()
	for _, in := range []*os.File{tty, noSize} {
		if w, h := terminalSize(in, tty); w != 132 || h != 50 {
			t.Errorf("size = %dx%d, want 132x50", w, h)
		}
	}
	if w, h := terminalSize(noSize, noSize); w != 80 || h != 24 {
		t.Errorf("size without a terminal = %dx%d, want 80x24", w, h)
	}
}
