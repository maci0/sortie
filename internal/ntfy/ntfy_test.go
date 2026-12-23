package ntfy

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const addr = "tcABCDEFGHIJKLMNOPQRSTUVWXYZ012345"

func TestWaitAddress(t *testing.T) {
	t.Parallel()
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/topic/json" || r.URL.Query().Get("poll") != "1" {
			http.NotFound(w, r)
			return
		}
		if polls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests) // retried, like ntfy.sh rate limiting
			return
		}
		fmt.Fprintln(w, `{"event":"open"}`)
		fmt.Fprintln(w, `not json`)
		fmt.Fprintf(w, `{"event":"message","message":"tailcat=%s"}`+"\n", addr)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: 10 * time.Millisecond}
	got, err := c.WaitAddress(context.Background(), "topic", 30*time.Second, func() error { return nil })
	if err != nil || got != addr {
		t.Fatalf("WaitAddress = %q, %v; want %q", got, err, addr)
	}
}

func TestWaitAddressAgentDied(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Millisecond}
	dead := errors.New("agent failed")
	if _, err := c.WaitAddress(context.Background(), "t", time.Minute, func() error { return dead }); !errors.Is(err, dead) {
		t.Errorf("err %v, want the alive error", err)
	}
}

func TestNewTopic(t *testing.T) {
	t.Parallel()
	a, err := NewTopicFrom(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewTopicFrom(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if a == b || !strings.HasPrefix(a, "sortie-") || len(a) != len("sortie-")+32 {
		t.Errorf("topics %q %q", a, b)
	}
	for _, c := range a[len("sortie-"):] {
		if !strings.ContainsRune("0123456789abcdef", c) {
			t.Errorf("topic %q suffix not hex", a)
			break
		}
	}
}

func TestWaitAddressTimeoutNamesLastPollError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Client{Base: "https://ntfy.invalid/", HTTP: &http.Client{Transport: inMemory(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		})}}
		_, err := c.WaitAddress(context.Background(), "t", 20*time.Millisecond, func() error { return nil })
		if err == nil || !strings.Contains(err.Error(), "429") {
			t.Errorf("timeout err = %v, want last poll error (429) named", err)
		}
	})
}

func TestWaitAddressTimeoutWithoutPollError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Client{Base: "https://ntfy.invalid/", HTTP: &http.Client{Transport: inMemory(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintln(w, `{"event":"open"}`)
		})}}
		_, err := c.WaitAddress(context.Background(), "t", 20*time.Millisecond, func() error { return nil })
		if err == nil || strings.Contains(err.Error(), "last poll error") {
			t.Errorf("timeout err = %v, want plain timeout with no poll error", err)
		}
	})
}

func TestPollIgnoresNonMessageAndShortAddrs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"event":"message","message":"tailcat=short"}`)
		fmt.Fprintln(w, `{"event":"message","message":"something else"}`)
		fmt.Fprintln(w, `{"event":"message","message":"prefix tailcat=`+addr+` suffix"}`)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: http.DefaultClient}
	got, err := c.poll(context.Background(), "topic")
	if err != nil || got != addr {
		t.Errorf("poll = %q, %v; want %q", got, err, addr)
	}
}

func TestPollBadStatusAndBadURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: http.DefaultClient}
	// empty body, 200 -> no address, no error
	if got, err := c.poll(context.Background(), "t"); got != "" || err != nil {
		t.Errorf("poll empty = %q, %v", got, err)
	}
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer badSrv.Close()
	c2 := &Client{Base: badSrv.URL + "/", HTTP: http.DefaultClient}
	if _, err := c2.poll(context.Background(), "t"); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("poll 500 err = %v, want 500", err)
	}
	badURL := &Client{Base: "://bad url/", HTTP: http.DefaultClient}
	if _, err := badURL.poll(context.Background(), "t"); err == nil {
		t.Error("poll with malformed base URL succeeded")
	}
}

// A poll body past maxPollBytes fails as soon as the cap is read, not after
// the whole body: here the server then stalls, so reading on would hang.
func TestPollStopsReadingAtCap(t *testing.T) {
	t.Parallel()
	line := strings.Repeat("x", 64<<10-1) + "\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for n := 0; n <= maxPollBytes; n += len(line) {
			fmt.Fprint(w, line)
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.poll(ctx, "topic"); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("poll = %v, want the size cap error before the stalled rest", err)
	}
}
