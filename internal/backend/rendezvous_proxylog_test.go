package backend

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
)

// tailscale's proxy lookup ignores Logf. It printed HTTPS_PROXY with its password on stderr at every launch.
// The variable is read once per process, so the listener runs in a child.
func TestTailcatListenerKeepsProxyPassword(t *testing.T) {
	const child = "SORTIE_TEST_PROXY_CHILD"
	if os.Getenv(child) != "" {
		s := &tailcat.Server{Logf: quietLog}
		const relay = `{"RegionID":1,"Nodes":[{"Name":"1","RegionID":1,"HostName":"relay.invalid","STUNPort":-1}]}`
		if err := json.Unmarshal([]byte(relay), &s.Region); err != nil {
			t.Fatal(err)
		}
		_, err := startListener(t.Context(), s)
		t.Fatalf("the parent did not stop this process: %v", err)
	}
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	asked := make(chan string, 1)
	go func() {
		defer cancel() // the lookup comes before the request
		c, err := proxy.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		if req, err := http.ReadRequest(bufio.NewReader(c)); err == nil {
			asked <- req.Method + " " + req.Host
		}
	}()
	c := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$")
	c.Env = append(os.Environ(), child+"=1", "NO_PROXY=", "no_proxy=", "HTTPS_PROXY=http://user:hunter2@"+proxy.Addr().String())
	c.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	_ = c.Run() // killed once the proxy was asked
	select {
	case got := <-asked:
		if got != "CONNECT relay.invalid:443" {
			t.Errorf("proxy was asked %q", got)
		}
	default:
		t.Fatalf("the relay was not reached through the proxy: %s", out.String())
	}
	if strings.Contains(out.String(), "hunter2") {
		t.Errorf("printed the proxy's password: %s", out.String())
	}
}
