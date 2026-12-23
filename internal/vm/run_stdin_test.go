package vm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// Like ssh: a command that exits 0 without reading all its input succeeded.
func TestRunCtxUnreadInput(t *testing.T) {
	_, s := setup(t)
	v := dialTest(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := v.RunCtx(ctx, "head -c 1 >/dev/null", endless{}, nil, nil); err != nil {
		t.Errorf("exit 0 with unread input = %v", err)
	}
	var exit *ssh.ExitError
	if err := v.RunCtx(ctx, "exit 3", endless{}, nil, nil); !errors.As(err, &exit) || exit.ExitStatus() != 3 {
		t.Errorf("exit 3 with unread input = %v", err)
	}
	full := errors.New("disk full")
	err := v.RunCtx(ctx, "echo x", endless{}, writerFunc(func([]byte) (int, error) { return 0, full }), nil)
	if !errors.Is(err, full) {
		t.Errorf("failed write with unread input = %v", err)
	}
}

// LongOutputCtx keeps the command, which embeds paths, out of its errors.
func TestRefusedCommandIsNotEchoed(t *testing.T) {
	conn := serveOnce(t, func(chans <-chan ssh.NewChannel) {
		for nc := range chans {
			if _, reqs, err := nc.Accept(); err == nil {
				ssh.DiscardRequests(reqs)
			}
		}
	})
	v, err := handshake(t.Context(), conn, "peer", nil, &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if _, err := v.LongOutputCtx(t.Context(), "cat /home/someone/secret"); err == nil || strings.Contains(err.Error(), "someone") {
		t.Errorf("refused command = %v, want an error without the command", err)
	}
}

// sshd reports the exit before output still in its pipe, so a connection lost in between cut the output.
// A failure counts too: diff exits 1 with the differences as output.
func TestRunCtxCutOutputIsReported(t *testing.T) {
	for _, status := range []byte{0, 1} {
		conn := serveOnce(t, func(chans <-chan ssh.NewChannel) {
			ch, reqs, err := (<-chans).Accept()
			if err != nil {
				return
			}
			_ = (<-reqs).Reply(true, nil)
			_, _ = ch.Write([]byte("part"))
			_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, status})
			// Returning drops the connection with the channel open.
		})
		v, err := handshake(t.Context(), conn, "peer", nil, &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey()})
		if err != nil {
			t.Fatal(err)
		}
		defer v.Close()
		var out strings.Builder
		err = v.RunCtx(t.Context(), "cat big", nil, &out, nil)
		if _, cut := errors.AsType[*ssh.ExitMissingError](err); !cut {
			t.Errorf("exit %d: RunCtx = %v after %q and a lost connection", status, err, out.String())
		}
	}
}
