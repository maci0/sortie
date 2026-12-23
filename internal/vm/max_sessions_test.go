package vm

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/sshtest"
)

// heldReader keeps its upload open until the server has refused the others more often than a lone session tries.
type heldReader struct {
	srv  *sshtest.Server
	stop time.Time
	r    io.Reader
}

func (h *heldReader) Read(p []byte) (int, error) {
	for h.srv.Refused() <= 2*sessionTries && time.Now().Before(h.stop) {
		time.Sleep(time.Millisecond)
	}
	return h.r.Read(p)
}

// A launch uploads its files at once over one connection. sshd refuses the sessions over MaxSessions, which
// hardened servers set below the number of files.
func TestUploadsOverMaxSessions(t *testing.T) {
	setVar(t, &sessionWait, time.Millisecond)
	srv, s := setup(t)
	srv.MaxSessions.Store(1)
	v := dialTest(t, s)
	errs := make([]error, 4)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			r := &heldReader{srv, time.Now().Add(10 * time.Second), strings.NewReader("data")}
			errs[i] = v.UploadCtx(t.Context(), fmt.Sprintf("~/%d", i), 0o600, r)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Errorf("uploads = %v", err)
	}
	if n := srv.Refused(); n <= 2*sessionTries {
		t.Errorf("the server refused %d sessions, too few to outlast a lone session's tries", n)
	}
	for i := range errs {
		if b, err := os.ReadFile(filepath.Join(srv.Home, fmt.Sprint(i))); err != nil || string(b) != "data" {
			t.Errorf("file %d = %q, %v", i, b, err)
		}
	}
}

// sshd frees a session a moment after the client saw it end. A server that refuses every session ends the run.
func TestRefusedSessionIsRetriedBriefly(t *testing.T) {
	setVar(t, &sessionWait, time.Millisecond)
	for _, tc := range []struct {
		name   string
		reason ssh.RejectionReason
		busy   int // refusals before the server accepts
		opens  int
		ok     bool
	}{
		{"freed late", ssh.ConnectionFailed, 2, 3, true},
		{"always refused", ssh.ConnectionFailed, 1000, 1 + sessionTries, false},
		{"prohibited", ssh.Prohibited, 1000, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opens := make(chan int, 1)
			conn := serveOnce(t, func(chans <-chan ssh.NewChannel) {
				n := 0
				defer func() { opens <- n }()
				for nc := range chans {
					if n++; n <= tc.busy {
						_ = nc.Reject(tc.reason, "open failed")
						continue
					}
					ch, reqs, err := nc.Accept()
					if err != nil {
						return
					}
					_ = (<-reqs).Reply(true, nil)
					_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
					_ = ch.Close()
				}
			})
			v, err := handshake(t.Context(), conn, "peer", nil, &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey()})
			if err != nil {
				t.Fatal(err)
			}
			err = v.RunCtx(t.Context(), "true", nil, nil, nil)
			v.Close()
			if (err == nil) != tc.ok {
				t.Errorf("RunCtx = %v", err)
			}
			if n := <-opens; n != tc.opens {
				t.Errorf("%d sessions requested, want %d", n, tc.opens)
			}
		})
	}
}
