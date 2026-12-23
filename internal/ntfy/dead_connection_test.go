package ntfy

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// silentConn drops what the client writes once dead is set, as a network the computer left does: no
// error, no answer.
type silentConn struct {
	net.Conn
	dead *atomic.Bool
}

func (c silentConn) Write(p []byte) (int, error) {
	if c.dead.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

// A computer that changes networks during the wait keeps an HTTP/2 connection that never answers. The
// polls must move to a new one, or they miss the address that waits on the topic.
func TestWaitAddressLeavesDeadConnection(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var polls atomic.Int32
		first := new(atomic.Bool)
		srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ProtoMajor != 2 {
				t.Errorf("poll over %s, want HTTP/2", r.Proto)
			}
			if polls.Add(1) > 1 {
				fmt.Fprintf(w, `{"event":"message","message":"tailcat=%s"}`, addr)
			}
		}))
		srv.EnableHTTP2 = true
		network := srv.Client().Transport.(*http.Transport)
		tr := defaultHTTPClient.Transport.(*http.Transport).Clone()
		defer tr.CloseIdleConnections()
		tr.Proxy = nil
		// A dialer turns off the HTTP/2 that the default client has without one.
		tr.ForceAttemptHTTP2 = true
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		dials := 0
		tr.DialContext = func(ctx context.Context, proto, address string) (net.Conn, error) {
			c, err := network.DialTLSContext(ctx, proto, address)
			if err != nil {
				return nil, err
			}
			dead := new(atomic.Bool)
			if dials++; dials == 1 {
				dead = first
			}
			return silentConn{c.(*tls.Conn).NetConn(), dead}, nil
		}
		c := &Client{Base: defaultBase, HTTP: &http.Client{Timeout: pollTimeout, Transport: tr}}
		got, err := c.WaitAddress(t.Context(), "topic", 15*time.Minute, func() error { first.Store(true); return nil })
		if err != nil || got != addr {
			t.Fatalf("WaitAddress = %q, %v after %d polls reached the server", got, err, polls.Load())
		}
	})
}
