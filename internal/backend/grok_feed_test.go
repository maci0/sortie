package backend

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// streamFrame encodes one message of a Connect server stream.
func streamFrame(flag byte, body string) string {
	return string(binary.BigEndian.AppendUint32([]byte{flag}, uint32(len(body)))) + body
}

func snapshotFrame(cursor string) string {
	return streamFrame(0, `{"snapshot":{"list":{"composers":[]},"resumeCursor":"`+cursor+`"}}`)
}

func eventFrame(agent, workflow, cursor string) string {
	return streamFrame(0, `{"event":{"event":{"bcId":"`+agent+`","kind":"BACKGROUND_COMPOSER_UPDATE_KIND_STATUS_CHANGED","workflowStatus":"CLOUD_AGENT_WORKFLOW_STATUS_`+workflow+`","updatedAtMs":"1798142186741"},"resumeCursor":"`+cursor+`"}}`)
}

// stalled sends nothing until the request ends, then its error.
type stalled struct{ ctx context.Context }

func (s stalled) Read([]byte) (int, error) { <-s.ctx.Done(); return 0, s.ctx.Err() }

// streamReply answers with frames and then stays open, or ends if closed.
func streamReply(r *http.Request, frames string, closed bool) *http.Response {
	body := io.Reader(strings.NewReader(frames))
	if !closed {
		body = io.MultiReader(body, stalled{r.Context()})
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/connect+json"}}, Body: io.NopCloser(body)}
}

// stubGrok sends every RPC to answer, without a network, so that it works in a synctest bubble.
func stubGrok(t *testing.T, answer func(method string, body map[string]any, r *http.Request) *http.Response) {
	t.Helper()
	oldToken, oldClient := rpcToken, rpcHTTPClient
	t.Cleanup(func() { rpcToken, rpcHTTPClient = oldToken, oldClient })
	rpcToken = func() (string, error) { return "tok", nil }
	rpcHTTPClient = &http.Client{Timeout: rpcTimeout, Transport: bootTransport(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if (method == grokStreamMethod || method == grokBootMethod) && len(b) > 5 {
			b = b[5:]
		}
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return answer(method, body, r), nil
	})}
}

// newPipeStream answers with a stream that send adds to.
func newPipeStream(r *http.Request) (resp *http.Response, send func(string)) {
	pr, pw := io.Pipe()
	context.AfterFunc(r.Context(), func() { pw.CloseWithError(r.Context().Err()) })
	resp = streamReply(r, "", true)
	resp.Body = pr
	return resp, func(frames string) { _, _ = io.WriteString(pw, frames) }
}

func jsonReply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Status: http.StatusText(code), Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestGrokFeedResumesWhereItStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cursors []any
		var connected []time.Time
		stubGrok(t, func(_ string, body map[string]any, r *http.Request) *http.Response {
			connected = append(connected, time.Now())
			cursors = append(cursors, body["resumeCursor"])
			switch len(cursors) {
			case 1:
				return streamReply(r, snapshotFrame("c0")+eventFrame("bc-1", "RUNNING", "c1")+eventFrame("bc-1", "RUNNING", "c2"), true)
			case 2: // a heartbeat moves the cursor too
				return streamReply(r, eventFrame("bc-1", "IDLE", "c3")+streamFrame(0, `{"heartbeat":{"resumeCursor":"c4"}}`), false)
			}
			return streamReply(r, streamFrame(0, `{"heartbeat":{"resumeCursor":"c5"}}`), false)
		})
		var changes []string
		feed := &GrokFeed{Changed: func(agent string, st Status) { changes = append(changes, agent+" "+string(st)) }}
		ctx, cancel := context.WithCancel(t.Context())
		go feed.Follow(ctx)
		synctest.Wait()
		if _, ok := feed.Status("bc-1"); ok {
			t.Error("a lost stream still vouches for a status")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if st, ok := feed.Status("bc-1"); !ok || st != Finished {
			t.Errorf("status = %s, %v", st, ok)
		}
		if _, ok := feed.Status("bc-2"); ok {
			t.Error("vouches for an agent the stream never named")
		}
		if _, ok := feed.States(); ok {
			t.Error("claims to know every agent without a Seed")
		}
		// Silence for longer than the heartbeats allow is a dead connection.
		time.Sleep(grokStreamSilence + 7*time.Second)
		cancel()
		synctest.Wait()
		if d := connected[2].Sub(connected[1]); d < grokStreamSilence || d > grokStreamSilence+2*time.Second {
			t.Errorf("left a silent stream after %s", d)
		}
		if want := []any{nil, "c2", "c4"}; !slices.Equal(cursors, want) {
			t.Errorf("resumed at %v, want %v", cursors, want)
		}
		if want := []string{"bc-1 running", "bc-1 finished"}; !slices.Equal(changes, want) {
			t.Errorf("changes = %v, want %v", changes, want)
		}
	})
}

func TestGrokFeedSeed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stubGrok(t, func(_ string, _ map[string]any, r *http.Request) *http.Response {
			return streamReply(r, snapshotFrame("c0")+eventFrame("bc-1", "IDLE", "c1")+eventFrame("bc-2", "RUNNING", "c2")+eventFrame("bc-3", "PONDERING", "c3")+
				streamFrame(0, `{"somethingNew":{}}`), false)
		})
		var changes []string
		feed := &GrokFeed{
			Seed: func(context.Context) (map[string]Status, error) {
				return map[string]Status{"bc-1": Running, "bc-2": Running}, nil
			},
			Changed: func(agent string, st Status) { changes = append(changes, agent+" "+string(st)) },
		}
		if _, ok := feed.States(); ok {
			t.Error("knows every agent before it connected")
		}
		ctx, cancel := context.WithCancel(t.Context())
		go feed.Follow(ctx)
		synctest.Wait()
		states, ok := feed.States()
		if want := map[string]Status{"bc-1": Finished, "bc-2": Running, "bc-3": Unknown}; !ok || !maps.Equal(states, want) {
			t.Errorf("states = %v, %v, want %v", states, ok, want)
		}
		if _, ok := feed.Status("bc-3"); ok {
			t.Error("vouches for a status it does not know")
		}
		if want := []string{"bc-1 finished", "bc-3 unknown"}; !slices.Equal(changes, want) {
			t.Errorf("changes = %v, want %v", changes, want)
		}
		cancel()
		synctest.Wait()
		if _, ok := feed.States(); ok {
			t.Error("still vouches after it ended")
		}
	})
}

// Callers read the agents themselves while the stream is down, so a server that refuses it only has to be
// asked rarely.
func TestGrokFeedBacksOffWhenRefused(t *testing.T) {
	for name, answer := range map[string]func(*http.Request) *http.Response{
		"no such method": func(*http.Request) *http.Response { return jsonReply(http.StatusNotFound, "404 Not Found") },
		"not a stream":   func(*http.Request) *http.Response { return jsonReply(http.StatusOK, "{}") },
		"logged out":     func(*http.Request) *http.Response { return jsonReply(http.StatusUnauthorized, "{}") },
		"seed fails":     func(r *http.Request) *http.Response { return streamReply(r, snapshotFrame("c0"), false) },
		"cursor expired": func(r *http.Request) *http.Response {
			return streamReply(r, streamFrame(2, `{"error":{"code":"out_of_range"}}`), false)
		},
		"huge message": func(r *http.Request) *http.Response { return streamReply(r, "\x00\xff\xff\xff\xff", false) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				stubGrok(t, func(_ string, _ map[string]any, r *http.Request) *http.Response { calls++; return answer(r) })
				feed := &GrokFeed{Seed: func(context.Context) (map[string]Status, error) { return nil, errors.New("no list") }}
				ctx, cancel := context.WithCancel(t.Context())
				go feed.Follow(ctx)
				time.Sleep(10 * time.Minute)
				if _, ok := feed.States(); ok {
					t.Error("vouches for states without a stream")
				}
				cancel()
				synctest.Wait()
				if calls < 7 || calls > 24 { // one per 30 to 90 seconds, plus three quick ones
					t.Errorf("%d connections in 10 minutes", calls)
				}
			})
		})
	}
}

func TestFeedStatusMatchesList(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind, workflow string
		archived       bool
		want           Status
	}{
		{"STATUS_CHANGED", "RUNNING", false, Running},
		{"CREATED", "NOT_YET_STARTED", false, Running},
		{"STATUS_CHANGED", "WAITING_FOR_BACKGROUND_WORK", false, Running},
		{"STATUS_CHANGED", "IDLE", false, Finished},
		{"STATUS_CHANGED", "ERROR", false, Failed},
		{"ARCHIVED", "IDLE", true, Stopped},
		{"STATUS_CHANGED", "ARCHIVED", false, Stopped},
		{"DELETED", "RUNNING", false, Stopped},
		{"STATUS_CHANGED", "EXPIRED", false, Unknown},
		{"STATUS_CHANGED", "", false, Unknown},
	} {
		if got := feedStatus("BACKGROUND_COMPOSER_UPDATE_KIND_"+tc.kind, "CLOUD_AGENT_WORKFLOW_STATUS_"+tc.workflow, tc.archived); got != tc.want {
			t.Errorf("%s %s = %s, want %s", tc.kind, tc.workflow, got, tc.want)
		}
	}
}

func TestGrokAgentPages(t *testing.T) {
	const entry = `{"bcId":"%","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}`
	page := func(more, token string, ids ...string) string {
		for i, id := range ids {
			ids[i] = strings.Replace(entry, "%", id, 1)
		}
		return `{"composers":[` + strings.Join(ids, ",") + `],"hasMore":` + more + `,"nextPageToken":"` + token + `"}`
	}
	for name, tc := range map[string]struct {
		pages    map[string]string // by the page token asked for
		agents   int
		complete bool
	}{
		"one page":        {map[string]string{"": page("false", "", "a", "b")}, 2, true},
		"three pages":     {map[string]string{"": page("true", "t1", "a", "b"), "t1": page("true", "t2", "c"), "t2": page("false", "", "d")}, 4, true},
		"moved meanwhile": {map[string]string{"": page("true", "t1", "a", "b"), "t1": page("false", "", "b", "c")}, 3, true},
		"no token":        {map[string]string{"": page("true", "", "a")}, 1, false},
		"same token":      {map[string]string{"": page("true", "t1", "a"), "t1": page("true", "t1", "b")}, 2, false},
		"never ends":      {map[string]string{"": page("true", "t1", "a"), "t1": page("true", "t2", "b"), "t2": page("true", "t1", "c")}, 3, false},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			calls := 0
			stubGrok(t, func(method string, body map[string]any, _ *http.Request) *http.Response {
				if method != "ListBackgroundComposers" {
					return jsonReply(http.StatusOK, `{}`)
				}
				mu.Lock()
				calls++
				mu.Unlock()
				token, _ := body["pageToken"].(string)
				return jsonReply(http.StatusOK, tc.pages[token])
			})
			states, err := GrokAgentStates(t.Context())
			if err != nil || len(states) != tc.agents {
				t.Errorf("states = %v, %v, want %d agents", states, err, tc.agents)
			}
			if calls > maxGrokPages {
				t.Errorf("%d calls", calls)
			}
			// doctor and recover must not take a part for the whole.
			if _, err := GrokSortieAgents(t.Context()); (err == nil) != tc.complete {
				t.Errorf("GrokSortieAgents error = %v, want complete = %v", err, tc.complete)
			}
		})
	}
}

func TestGrokFeedPreservesCursorAndIgnoresEmptyID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cursors []any
		stubGrok(t, func(_ string, body map[string]any, r *http.Request) *http.Response {
			cursors = append(cursors, body["resumeCursor"])
			var resp *http.Response
			if len(cursors) == 1 {
				// Event omits resumeCursor and another event has empty bcId.
				frames := snapshotFrame("c0") +
					eventFrame("bc-1", "RUNNING", "") +
					eventFrame("", "ERROR", "")
				resp = streamReply(r, frames, true)
				resp.Header.Set("Content-Type", "Application/Connect+JSON ; charset=utf-8")
				return resp
			}
			return streamReply(r, streamFrame(0, `{"heartbeat":{"resumeCursor":"c1"}}`), false)
		})
		var changes []string
		feed := &GrokFeed{Changed: func(agent string, st Status) { changes = append(changes, agent+" "+string(st)) }}
		ctx, cancel := context.WithCancel(t.Context())
		go feed.Follow(ctx)
		synctest.Wait()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(cursors) < 2 || cursors[1] != "c0" {
			t.Errorf("resumed cursors = %v, want second connection at c0", cursors)
		}
		if want := []string{"bc-1 running"}; !slices.Equal(changes, want) {
			t.Errorf("changes = %v, want %v", changes, want)
		}
	})
}
