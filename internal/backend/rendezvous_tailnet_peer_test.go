package backend

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
)

// Until the VM joins, the name can reach another DNS server than MagicDNS, whose answer names a host
// outside the tailnet. Its address report must not be read.
func TestTailnetIgnoresHostsOutsideTheTailnet(t *testing.T) {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(TailnetPort)))
	if err != nil {
		t.Skip(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("tailcat=tcABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn0123"))
	}))
	_ = srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	defer srv.Close()
	timing := ntfy.Default().WithSleep(func(context.Context, time.Duration) error { return nil })
	got, err := TailnetRendezvous{Timing: timing}.WaitAddress(t.Context(), "127.0.0.1", 10*time.Second, func() error { return nil })
	if got != "" || err == nil {
		t.Errorf("WaitAddress = %q, %v; want a timeout", got, err)
	}
}

func TestTailnetOnly(t *testing.T) {
	for addr, ok := range map[string]bool{
		"100.64.0.1:8467": true, "100.127.255.254:8467": true, "[fd7a:115c:a1e0::1]:8467": true,
		"100.128.0.1:8467": false, "192.168.1.1:8467": false, "203.0.113.1:8467": false,
		"127.0.0.1:8467": false, "[fd00::1]:8467": false, "[::1]:8467": false,
	} {
		if err := tailnetOnly("tcp", addr, nil); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
}
