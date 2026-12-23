package github

import (
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/deadnet"
)

// A computer that changes networks keeps an HTTP/2 connection that never answers. A call must move to a new
// one, or it and every later call of the command wait for nothing.
func TestCallLeavesDeadConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New("fixture")
		var leave func()
		c.http, leave = deadnet.Client(t, defaultHTTPClient, func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"private":true}`)
		})
		for _, name := range []string{"before", "after"} {
			start := time.Now()
			private, err := c.RepoPrivate(t.Context(), "owner/repo")
			if waited := time.Since(start); err != nil || !private || waited > assetStall {
				t.Fatalf("%s the network change: RepoPrivate = %v, %v after %v", name, private, err, waited)
			}
			leave()
		}
	})
}
