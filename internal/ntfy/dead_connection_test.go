package ntfy

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/deadnet"
)

// A computer that changes networks during the wait keeps an HTTP/2 connection that never answers. The
// polls must move to a new one, or they miss the address that waits on the topic.
func TestWaitAddressLeavesDeadConnection(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var polls atomic.Int32
		hc, leave := deadnet.Client(t, defaultHTTPClient, func(w http.ResponseWriter, _ *http.Request) {
			if polls.Add(1) > 1 {
				fmt.Fprintf(w, `{"event":"message","message":"tailcat=%s"}`, addr)
			}
		})
		c := &Client{Base: defaultBase, HTTP: hc}
		got, err := c.WaitAddress(t.Context(), "topic", 15*time.Minute, func() error { leave(); return nil })
		if err != nil || got != addr {
			t.Fatalf("WaitAddress = %q, %v after %d polls reached the server", got, err, polls.Load())
		}
	})
}
