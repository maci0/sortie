package ntfy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// A server per input exhausts loopback ports during sustained fuzzing.
type pollBody []byte

func (body pollBody) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
}

// FuzzPoll fuzzes poll, the parser for ntfy topic messages. Anyone who can
// post to the (secret but guessable-by-design-bounded) topic controls these
// bytes, and poll's answer gates which VM gets the SSH keys: an accepted
// address must be exactly a tailcat= token (tc + >=20 [A-Za-z0-9_-]), the
// first distinct report wins, a second different one is ErrConflict, and
// malformed/oversized input must degrade to "no address" or an error,
// never to a guessed address, a panic, or an unbounded read.
func FuzzPoll(f *testing.F) {
	for _, body := range []string{
		`{"event":"message","message":"tailcat=` + addr + `"}` + "\n",
		`{"event":"open"}` + "\n" + `{"event":"message","message":"tailcat=` + addr + `"}` + "\n",
		`{"message":"tailcat=tcAAAAAAAAAAAAAAAAAAAA tailcat=tcBBBBBBBBBBBBBBBBBBBB"}` + "\n",
		`not json` + "\n" + `{"event":"message","message":"tailcat=short"}` + "\n",
		`{"event":"message","message":"tailcat=tcAAAAAAAAAAAAAAAAAAAA"}` + "\n" +
			`{"event":"message","message":"tailcat=tcBBBBBBBBBBBBBBBBBBBB"}` + "\n",
		`{"event":"message","message":"tailcat=tcAAAAAAAAAAAAAAAAAAAA"}` + "\n" +
			`{"event":"message","message":"tailcat=tcAAAAAAAAAAAAAAAAAAAA"}` + "\n",
		`{"event":"message","message":"prefix tailcat=` + addr + ` suffix"}` + "\n",
		`{"message":123}` + "\n",
		``,
		`{"event":"message","message":"tailcat="}` + "\n",
		`{"event":"message","message":"tailcat=tc` + strings.Repeat("A", 100) + `"}` + "\n",
	} {
		f.Add([]byte(body))
		f.Add([]byte(body + body))
	}
	addrReOracle := regexp.MustCompile(`tailcat=(tc[A-Za-z0-9_-]{20,})`)
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 64<<10 {
			return
		}
		c := &Client{Base: "https://example.invalid/", HTTP: &http.Client{Transport: pollBody(body)}}
		got, err := c.poll(context.Background(), "topic")
		if err != nil && !errors.Is(err, ErrConflict) {
			if got != "" {
				t.Fatalf("poll(%q) = %q with err %v, want empty", body, got, err)
			}
			return
		}
		// Oracle over the well-formed JSON message lines poll sees: first
		// distinct tailcat= token wins; malformed lines are skipped.
		var want string
		conflict := false
		for line := range strings.SplitSeq(string(body), "\n") {
			var m struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				continue
			}
			for _, s := range addrReOracle.FindAllStringSubmatch(m.Message, -1) {
				if want == "" {
					want = s[1]
				} else if s[1] != want {
					conflict = true
				}
			}
		}
		if conflict != errors.Is(err, ErrConflict) {
			t.Fatalf("poll(%q) = %q, %v, want conflict=%t", body, got, err, conflict)
		}
		if conflict {
			want = ""
		}
		if got != want {
			t.Fatalf("poll(%q) = %q; want first tailcat token %q present in a JSON message line", body, got, want)
		}
		if got != "" && !addrReOracle.MatchString("tailcat="+got) {
			t.Fatalf("poll(%q) accepted %q not matching tailcat=tc[A-Za-z0-9_-]{20,}", body, got)
		}
	})
}
