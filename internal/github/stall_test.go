package github

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/retry"
)

// pipeClient answers the request on each new connection with a 200 of the given length, whose body
// send writes. The connection is in memory, so in a synctest bubble only the fake clock moves the
// timeouts, however late a busy host schedules either side.
func pipeClient(attempts, length int, send func(net.Conn)) *Client {
	c := New("")
	c.retryPolicy = &retry.Policy{Attempts: attempts}
	c.http = &http.Client{Transport: &http.Transport{DialTLSContext: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			if _, err := http.ReadRequest(bufio.NewReader(server)); err != nil {
				return
			}
			_, _ = fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: %d\r\n\r\n", length)
			send(server)
		}()
		return client, nil
	}}}
	return c
}

// A download still moving outlives both the client's total timeout and the stall limit.
func TestSlowAssetDownloadOutlivesTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const size = 10
		c := pipeClient(1, size, func(conn net.Conn) {
			for range size {
				time.Sleep(assetStall - time.Second)
				_, _ = io.WriteString(conn, "x")
			}
		})
		c.http.Timeout = assetStall / 2
		sum, err := c.downloadTo(t.Context(), "https://github.com/x", filepath.Join(t.TempDir(), "f"))
		if err != nil || sum != sha256Hex([]byte(strings.Repeat("x", size))) {
			t.Fatalf("downloadTo = %q, %v", sum, err)
		}
	})
}

func TestStalledAssetDownloadRetriesThenTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hits := make(chan struct{}, 10)
		c := pipeClient(2, 2, func(conn net.Conn) {
			hits <- struct{}{}
			_, _ = io.WriteString(conn, "x")
			_, _ = io.Copy(io.Discard, conn) // until the client hangs up
		})
		start := time.Now()
		_, err := c.downloadTo(t.Context(), "https://github.com/x", filepath.Join(t.TempDir(), "f"))
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
		if len(hits) != 2 || time.Since(start) != 2*assetStall {
			t.Fatalf("attempts = %d in %v, want 2 of %v each", len(hits), time.Since(start), assetStall)
		}
	})
}

// A network that drops packets, or a peer that accepts and then says nothing, must not hold a call for
// the whole httpTimeout on each of its attempts.
func TestSilentConnectionFailsSoon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := defaultHTTPClient.Transport.(*http.Transport).Clone()
		tr.Proxy = nil // net/http gives a proxy's CONNECT a minute of its own
		dials := 0
		tr.DialContext = func(context.Context, string, string) (net.Conn, error) {
			dials++
			client, server := net.Pipe()
			go func() {
				defer server.Close()
				_, _ = io.Copy(io.Discard, server)
			}()
			return client, nil
		}
		c := New("")
		c.http = &http.Client{Timeout: defaultHTTPClient.Timeout, Transport: tr}
		start := time.Now()
		if _, err := c.LatestRelease(t.Context(), "o/r"); err == nil {
			t.Fatal("LatestRelease over a silent connection = nil error")
		}
		if took := time.Since(start); dials != retry.Network.Attempts || took > 3*time.Minute+time.Second {
			t.Errorf("gave up after %d attempts in %v", dials, took)
		}
	})
}
