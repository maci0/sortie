// Package deadnet gives HTTP tests a computer that changes networks: its first connection stops answering
// without an error, and later ones work.
package deadnet

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// conn drops what the client writes once dead is set.
type conn struct {
	net.Conn
	dead *atomic.Bool
}

func (c conn) Write(p []byte) (int, error) {
	if c.dead.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

// Client returns a copy of base that reaches h over HTTP/2 whatever host it asks for, and leave, which
// silences the first connection. Call it in a synctest bubble.
func Client(t *testing.T, base *http.Client, h http.HandlerFunc) (c *http.Client, leave func()) {
	t.Helper()
	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("request over %s, want HTTP/2", r.Proto)
		}
		h(w, r)
	}))
	srv.EnableHTTP2 = true
	network := srv.Client().Transport.(*http.Transport)
	tr := base.Transport.(*http.Transport).Clone()
	t.Cleanup(tr.CloseIdleConnections)
	tr.Proxy = nil
	// A dialer turns off the HTTP/2 that a client has without one.
	tr.ForceAttemptHTTP2 = true
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	first, dialed := new(atomic.Bool), new(atomic.Bool)
	tr.DialContext = func(ctx context.Context, proto, address string) (net.Conn, error) {
		c, err := network.DialTLSContext(ctx, proto, address)
		if err != nil {
			return nil, err
		}
		dead := first
		if dialed.Swap(true) {
			dead = new(atomic.Bool)
		}
		return conn{c.(*tls.Conn).NetConn(), dead}, nil
	}
	return &http.Client{Timeout: base.Timeout, Transport: tr}, func() { first.Store(true) }
}
