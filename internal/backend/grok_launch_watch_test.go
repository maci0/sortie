package backend

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

const (
	noVMReply   = `{"code":"not_found","message":"Cloud Agent machine is gone. (cursorServerUrlReason=MACHINE_NOT_PROVISIONED)"}`
	noPodReply  = `{"code":"not_found","message":"pod not found in backgroundComposerPod kv"}` // for a moment after the launch
	noFileReply = `{"code":"not_found","message":"File not found (machineFileReason=FILE_NOT_FOUND)"}`
	infoReply   = `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_%"}}}`
)

var tailcatLog = "# Selected bootstrap relay region 301, New York City\n# 🐈 Server listening with saved key \"/tmp/sortie-tailcat-AbCdEf/tc.private.json\": " + testVMAddr + "\n"

// quietRendezvous is a channel on which the VM never reports.
func quietRendezvous(every time.Duration) Rendezvous {
	return NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.invalid/", PollEvery: every, HTTP: &http.Client{Transport: bootTransport(func(*http.Request) (*http.Response, error) {
		return jsonReply(http.StatusOK, ""), nil
	})}}}
}

func fileReply(content string) *http.Response {
	b, _ := json.Marshal(map[string]string{"content": content})
	return jsonReply(http.StatusOK, string(b))
}

const launchedAgent = "bc-22222222-3333-4444-8555-666666666666"

var launchedTopic = "sortie-" + strings.Repeat("0a", 16)

func launchedSession() *session.Session {
	return &session.Session{ID: "20261225-040000", Backend: "grok", Profile: "shell", Agent: launchedAgent, Topic: launchedTopic}
}

// The VM's log holds the address whether or not its report arrives.
func TestGrokLaunchReadsAddressFromVM(t *testing.T) {
	for name, rendezvous := range map[string]Rendezvous{
		"other channel": quietRendezvous(time.Hour),
		// The VM reports to the listener of the launcher that was killed.
		"after a restart": &TailcatRendezvous{Timing: &ntfy.Client{}, listen: func(context.Context) (reportListener, error) {
			return nil, errors.New("opened a listener nobody knows")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var paths []any
				stubGrok(t, func(method string, body map[string]any, r *http.Request) *http.Response {
					switch method {
					case grokStreamMethod:
						return streamReply(r, snapshotFrame("c0"), false)
					case "ReadMachineTextFile":
						paths = append(paths, body["path"])
						switch at := time.Since(start); {
						case at < 6*time.Second:
							return jsonReply(http.StatusNotFound, noVMReply)
						case at < 30*time.Second:
							return jsonReply(http.StatusNotFound, noFileReply)
						case at < 32*time.Second:
							return fileReply("# Selected bootstrap relay region 301, New York City\n")
						}
						return fileReply(tailcatLog)
					}
					return jsonReply(http.StatusOK, strings.Replace(infoReply, "%", "RUNNING", 1))
				})
				s, log := launchedSession(), &strings.Builder{}
				err := provisionCloud(t.Context(), grok{}, s, Env{Rendezvous: rendezvous, Log: log}, 540, nil)
				if err != nil || s.Addr != testVMAddr || s.Transport != session.TransportTailcat || s.Topic != "" {
					t.Fatalf("session %+v, %v", s, err)
				}
				if d := time.Since(start); d > 35*time.Second {
					t.Errorf("found after %s", d)
				}
				if paths[0] != bootLogPath(launchedTopic) {
					t.Errorf("read %v", paths[0])
				}
				if n := strings.Count(log.String(), "the VM has started (6s)"); n != 1 {
					t.Errorf("log = %q", log)
				}
			})
		})
	}
}

// An error says how far the VM got. The API may also not answer at all.
func TestGrokLaunchSaysWhereItStopped(t *testing.T) {
	for name, tc := range map[string]struct {
		code      int
		body      string
		want, not string
	}{
		"no VM":           {http.StatusNotFound, noVMReply, "(" + bootNoVM + ")", ""},
		"connection info": {http.StatusBadRequest, `{"message":"not ready yet. (cursorServerUrlReason=NO_VM_CONNECTION_INFO_YET)"}`, "(" + bootNoVM + ")", ""},
		"no pod":          {http.StatusNotFound, noPodReply, "(" + bootNoVM + ")", ""},
		"no setup":        {http.StatusNotFound, noFileReply, "(" + bootNoSetup + ")", ""},
		"no address":      {http.StatusOK, `{"content":"# starting"}`, "(" + bootNoAddress + ")", ""},
		"API gone":        {http.StatusNotFound, "404 Not Found", "no tailcat address", bootNoVM},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				reads := 0
				stubGrok(t, func(method string, _ map[string]any, _ *http.Request) *http.Response {
					switch method {
					case "ReadMachineTextFile":
						reads++
						return jsonReply(tc.code, tc.body)
					case "GetBackgroundComposerInfo":
						return jsonReply(http.StatusOK, strings.Replace(infoReply, "%", "RUNNING", 1))
					}
					return jsonReply(http.StatusNotFound, "404 Not Found")
				})
				err := provisionCloud(t.Context(), grok{}, launchedSession(), Env{Rendezvous: quietRendezvous(5 * time.Second)}, 540, nil)
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), tc.want) || tc.not != "" && strings.Contains(err.Error(), tc.not) {
					t.Errorf("error = %v, want %q", err, tc.want)
				}
				if tc.not != "" && reads != 1 {
					t.Errorf("asked a refusing API %d times", reads)
				}
			})
		})
	}
}

// Without the VM's log nothing can tell a resumed launch its address, so it must not wait for it.
func TestGrokResumedLaunchNeedsLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stubGrok(t, func(method string, _ map[string]any, r *http.Request) *http.Response {
			if method == grokStreamMethod {
				return streamReply(r, snapshotFrame("c0"), false)
			}
			if method == "ReadMachineTextFile" {
				return jsonReply(http.StatusForbidden, `{"code":"permission_denied"}`)
			}
			return jsonReply(http.StatusOK, strings.Replace(infoReply, "%", "RUNNING", 1))
		})
		start := time.Now()
		s := launchedSession()
		err := provisionCloud(t.Context(), grok{}, s, Env{Rendezvous: &TailcatRendezvous{Timing: &ntfy.Client{}}}, 540, nil)
		if err == nil || !strings.Contains(err.Error(), "launch again") || time.Since(start) > time.Minute || s.Topic == "" {
			t.Errorf("after %s: %v, session %+v", time.Since(start), err, s)
		}
	})
}

// The launcher can die between saving the agent's ID and asking Grok for the agent.
func TestGrokResumedLaunchWithoutAgent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stubGrok(t, func(method string, _ map[string]any, r *http.Request) *http.Response {
			if method == grokStreamMethod {
				return streamReply(r, snapshotFrame("c0"), false)
			}
			return jsonReply(http.StatusNotFound, `{"code":"not_found","details":[{"debug":{"details":{"detail":"Background composer not found."}}}]}`)
		})
		start := time.Now()
		err := provisionCloud(t.Context(), grok{}, launchedSession(), Env{Rendezvous: &TailcatRendezvous{Timing: &ntfy.Client{}}}, 540, nil)
		if err == nil || !strings.Contains(err.Error(), "Grok has no agent "+launchedAgent) {
			t.Errorf("error = %v", err)
		}
		if d := time.Since(start); d < agentAppears || d > 2*agentAppears {
			t.Errorf("gave up after %s", d)
		}
	})
}

// The stream replaces the status polls of a running agent, and tells at once when its turn ends.
func TestGrokLaunchFollowsStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		status, polls := "RUNNING", 0
		start := time.Now()
		stubGrok(t, func(method string, _ map[string]any, r *http.Request) *http.Response {
			mu.Lock()
			defer mu.Unlock()
			switch method {
			case grokStreamMethod:
				reply, send := newPipeStream(r)
				go func() {
					send(snapshotFrame("c0") + eventFrame("bc-other", "ERROR", "c1") + eventFrame(launchedAgent, "RUNNING", "c2"))
					for range 4 {
						time.Sleep(20 * time.Second)
						send(streamFrame(0, `{"heartbeat":{"resumeCursor":"c3"}}`))
					}
					mu.Lock()
					status = "ERROR"
					mu.Unlock()
					send(eventFrame(launchedAgent, "ERROR", "c4"))
				}()
				return reply
			case "GetBackgroundComposerInfo":
				polls++
				return jsonReply(http.StatusOK, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_`+status+`"},"startError":{"error":"ERROR_CUSTOM_MESSAGE","details":{"title":"Cloud Agent Error","detail":"No\u001b[31m capacity."}}}}`)
			case "ReadMachineTextFile":
				return jsonReply(http.StatusNotFound, noVMReply)
			}
			return jsonReply(http.StatusOK, `{}`)
		})
		err := provisionCloud(t.Context(), grok{}, launchedSession(), Env{Rendezvous: quietRendezvous(7 * time.Second)}, 540, nil)
		if d := time.Since(start); d != 80*time.Second {
			t.Errorf("noticed after %s, want at the event after 80s", d)
		}
		if err == nil || !strings.Contains(err.Error(), "is failed before its VM came up") || !strings.Contains(err.Error(), `capacity."`) || !strings.Contains(err.Error(), bootNoVM) || strings.Contains(err.Error(), "\x1b") {
			t.Errorf("error = %v", err)
		}
		if polls > 2 { // before the stream answered, and after the event
			t.Errorf("asked %d times for the status of an agent the stream reports", polls)
		}
	})
}

// A listener whose report is no longer needed still answers it, which spares the agent its retries.
func TestCloseAfterReport(t *testing.T) {
	t.Parallel()
	rv := openLocal(t)
	closed := make(chan struct{})
	go func() { closeAfterReport(rv); close(closed) }()
	if answer := report(t, rv, "tailcat="+testVMAddr+"\n"); answer != "ok\n" {
		t.Errorf("answer = %q", answer)
	}
	select {
	case <-closed:
	case <-time.After(reportLinger / 2):
		t.Error("still open after the report")
	}
}

// The agent starts SSH when the boot step does not, so the announcement must not go on against an API that
// refuses it, nor in a hurry for a VM that takes long.
func TestBootAnnouncementGivesUp(t *testing.T) {
	const unknown = `{"code":"not_found","details":[{"debug":{"details":{"detail":"Background composer not found."}}}]}`
	for name, tc := range map[string]struct {
		code     int
		body     string
		min, max int
	}{
		"no such method": {http.StatusNotFound, "404 Not Found", 1, 1},
		"forbidden":      {http.StatusForbidden, `{"code":"permission_denied"}`, 1, 1},
		"no VM":          {http.StatusNotFound, noVMReply, 380, 410},
		"no pod":         {http.StatusNotFound, noPodReply, 380, 410},
		"other lookup":   {http.StatusNotFound, `{"code":"not_found","message":"x not found"}`, 380, 410},
		"agent unknown":  {http.StatusNotFound, unknown, 380, 410},
		"server error":   {http.StatusBadGateway, "", 380, 410},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				writes := 0
				stubGrok(t, func(method string, _ map[string]any, _ *http.Request) *http.Response {
					if method != "WriteMachineTextFile" {
						t.Errorf("called %s", method)
					}
					writes++
					return jsonReply(tc.code, tc.body)
				})
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
				defer cancel()
				rv := &BootRendezvous{TailcatRendezvous: &TailcatRendezvous{ln: localListener{}}, agent: launchedAgent, topic: launchedTopic}
				rv.announce(ctx)
				if writes < tc.min || writes > tc.max {
					t.Errorf("wrote %d times in 10 minutes, want %d to %d", writes, tc.min, tc.max)
				}
			})
		})
	}
}

func TestGrokFeedDoesNotClobberConflictError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		followups := 0
		conflict := NtfyRendezvous{&ntfy.Client{Base: "https://ntfy.invalid/", PollEvery: time.Millisecond, HTTP: &http.Client{Transport: bootTransport(func(*http.Request) (*http.Response, error) {
			return jsonReply(http.StatusOK, `{"message":"tailcat=`+testVMAddr+`"}`+"\n"+`{"message":"tailcat=`+testVMAddr+`x"}`+"\n"), nil
		})}}}
		stubGrok(t, func(method string, _ map[string]any, r *http.Request) *http.Response {
			switch method {
			case grokStreamMethod:
				return streamReply(r, snapshotFrame("c0")+eventFrame(launchedAgent, "ERROR", "c1"), false)
			case "GetBackgroundComposerInfo":
				time.Sleep(50 * time.Millisecond)
				return jsonReply(http.StatusOK, strings.Replace(infoReply, "%", "ERROR", 1))
			case "AddAsyncFollowupBackgroundComposer":
				mu.Lock()
				followups++
				mu.Unlock()
				return jsonReply(http.StatusOK, `{}`)
			case "ReadMachineTextFile":
				return jsonReply(http.StatusNotFound, noVMReply)
			}
			return jsonReply(http.StatusOK, `{}`)
		})
		err := provisionCloud(t.Context(), grok{}, launchedSession(), Env{Rendezvous: conflict}, grokWaitS, nil)
		if !errors.Is(err, ntfy.ErrConflict) {
			t.Fatalf("err = %v, want ErrConflict preserved", err)
		}
		if followups != 0 {
			t.Errorf("followups = %d, want 0 after conflict", followups)
		}
	})
}
