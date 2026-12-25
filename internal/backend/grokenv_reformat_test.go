//go:build unix

package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A read-back reformatted by the server (compact, unescaped) must still
// verify: deployOneGrokEnv compares values (sameJSON), not text, else
// every launch whose environment holds non-ASCII reports the write lost.
func TestDeployOneGrokEnvReformattedReadback(t *testing.T) {
	var mu sync.Mutex
	stored := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/SetPersonalEnvironmentJson"):
			var v any
			if err := json.Unmarshal([]byte(body["environmentJson"]), &v); err != nil {
				t.Error(err)
			}
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			_ = enc.Encode(v)
			stored = buf.String()
			fmt.Fprint(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/GetPersonalEnvironmentJson"):
			_ = json.NewEncoder(w).Encode(map[string]string{"environmentJson": stored})
		}
	}))
	t.Cleanup(srv.Close)
	stubRPC(t, srv)

	envJSON := "{\"install\":\"café <deps>\",\"terminals\":[]}"
	if _, err := deployOneGrokEnv(context.Background(), "github.com/o/r", envJSON); err != nil {
		t.Errorf("reformatted readback rejected: %v", err)
	}
}
