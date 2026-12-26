package backend

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The boot stream stays open after its last event, and its output can hold secrets.
func TestGrokLaunchErrorQuotesBootEvents(t *testing.T) {
	const (
		creating = `{"updatedStatus":{"creating":{}}}`
		running  = `{"updatedStatus":{"running":{}}}`
		output   = `{"event":{"eventId":"e","event":{"startStderr":"TOKEN=secret","creationTimestamp":"1798170220380"}}}`
		installs = `{"event":{"eventId":"e","event":{"installExitCode":"0","creationTimestamp":"1798170220380"}}}`
		starts   = `{"event":{"eventId":"e","event":{"startExitCode":"4","creationTimestamp":"1798170220380"}}}`
	)
	for name, tc := range map[string]struct {
		messages []string // nil: Grok refuses the stream
		want     string   // "" for no trouble
	}{
		"healthy":          {[]string{creating, running, installs}, ""},
		"start failed":     {[]string{creating, running, installs, output, starts}, "(the start command of the Grok environment ended with exit code 4)"},
		"retried":          {[]string{starts, strings.Replace(starts, "4", "0", 1)}, ""},
		"creating":         {[]string{creating}, "(Grok is still creating the VM)"},
		"queued":           {[]string{`{"updatedStatus":{"creating":{"phase":"POD_CREATING_PHASE_QUEUED","slowStep":{"name":"pull","outputTail":"TOKEN=secret"}}}}`}, `(Grok is still creating the VM: "QUEUED, pull")`},
		"failed":           {[]string{creating, `{"updatedStatus":{"failed":{"reason":"no\u001b[31m room\nleft","errorReason":"ERROR_REASON_NO_CAPACITY"}}}`}, `(Grok says the VM failed: "no�[31m room left, ERROR_REASON_NO_CAPACITY")`},
		"terminated":       {[]string{running, `{"updatedStatus":{"terminated":{"reason":"idle","exitCode":137}}}`}, `(Grok says the VM was terminated: "idle")`},
		"unknown fields":   {[]string{`{"event":{"event":{"startExitCode":{}}}}`, `{"other":1}`, starts}, "exit code 4"},
		"secret topic":     {[]string{`{"updatedStatus":{"failed":{"reason":"no ` + launchedTopic + `"}}}`}, `(Grok says the VM failed: "no [redacted]")`},
		"secret topic tag": {[]string{`{"updatedStatus":{"failed":{"reason":"lock /tmp/tc-` + bootTopicTag(launchedTopic) + `.lock failed"}}}`}, `(Grok says the VM failed: "lock /tmp/tc-[redacted].lock failed")`},
		"refused":          {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				asked := time.Time{}
				stubGrok(t, func(method string, body map[string]any, r *http.Request) *http.Response {
					switch method {
					case grokBootMethod:
						asked = time.Now()
						if body["bcId"] != launchedAgent {
							t.Errorf("asked for %v", body)
						}
						if tc.messages == nil {
							return jsonReply(http.StatusNotFound, "404 Not Found")
						}
						frames := ""
						for _, m := range tc.messages {
							frames += streamFrame(0, m)
						}
						return streamReply(r, frames, false)
					case "ReadMachineTextFile":
						return jsonReply(http.StatusNotFound, noVMReply)
					case "GetBackgroundComposerInfo":
						return jsonReply(http.StatusOK, strings.Replace(infoReply, "%", "RUNNING", 1))
					}
					return jsonReply(http.StatusNotFound, "404 Not Found")
				})
				err := provisionCloud(t.Context(), grok{}, launchedSession(), Env{Rendezvous: quietRendezvous(5 * time.Second)}, 540, nil)
				if err == nil || !strings.Contains(err.Error(), "("+bootNoVM+")") {
					t.Fatalf("error = %v", err)
				}
				if asked.IsZero() || time.Since(asked) > 2*bootEventsPause {
					t.Errorf("asked at %v, answered %s later", asked, time.Since(asked))
				}
				trouble := strings.Contains(err.Error(), "Grok is still") || strings.Contains(err.Error(), "Grok says") || strings.Contains(err.Error(), "exit code")
				if !strings.Contains(err.Error(), tc.want) || trouble != (tc.want != "") || strings.Contains(err.Error(), "secret") {
					t.Errorf("error = %v, want %q", err, tc.want)
				}
			})
		})
	}
}

// Grok's answers of 2026-12-25. The explanation of the first ends beyond Body.
func TestRPCErrorShowsExplanation(t *testing.T) {
	const branch = `The starting branch or commit \"no-such-branch\" does not exist in o/r. It may have been deleted after its pull request merged. Choose an existing branch and try again.`
	for name, tc := range map[string]struct{ body, want string }{
		"explained":  {`{"code":"not_found","message":"Error","details":[{"type":"aiserver.v1.ErrorDetails","value":"` + strings.Repeat("Q", 400) + `","debug":{"error":"ERROR_CUSTOM_MESSAGE","details":{"title":"GitHub branch not found","detail":"` + branch + `"}}}]}`, strings.ReplaceAll(branch, `\`, "")},
		"message":    {`{"code":"not_found","message":"File not found (machineFileReason=FILE_NOT_FOUND)"}`, "File not found (machineFileReason=FILE_NOT_FOUND)"},
		"controls":   {`{"message":"a\u001b[31m\nb"}`, "a�[31m b"},
		"no message": {`{"code":"permission_denied"}`, `{"code":"permission_denied"}`},
		"not JSON":   {"upstream down", "upstream down"},
		"long":       {`{"message":"` + strings.Repeat("x", 4<<10) + `"}`, strings.Repeat("x", maxRPCDetailBytes)},
	} {
		t.Run(name, func(t *testing.T) {
			stubGrok(t, func(string, map[string]any, *http.Request) *http.Response {
				return jsonReply(http.StatusNotFound, tc.body)
			})
			err := rpc(t.Context(), "Method", nil, nil)
			if want := "Method: Not Found: " + tc.want; err == nil || err.Error() != want {
				t.Errorf("error = %v, want %s", err, want)
			}
		})
	}
}

func TestGrokErrorClassificationPastBodySnippet(t *testing.T) {
	pad := strings.Repeat("Q", 600)
	connectErr := func(detail string) string {
		return `{"code":"not_found","message":"Error","details":[{"type":"aiserver.v1.ErrorDetails","value":"` + pad + `","debug":{"error":"ERROR_CUSTOM_MESSAGE","details":{"detail":"` + detail + `"}}}]}`
	}
	for _, tc := range []struct {
		name   string
		code   int
		method string
		detail string
		check  func(error) bool
	}{
		{"plan limit", http.StatusTooManyRequests, grokStartMethod, "You have reached the limit of running agents", grokPlanLimit},
		{"missing agent", http.StatusNotFound, "GetBackgroundComposerInfo", "Background composer not found.", grokAgentMissing},
		{"machine file missing", http.StatusNotFound, "ReadMachineTextFile", "File not found (machineFileReason=FILE_NOT_FOUND)", func(err error) bool { return errors.Is(machineErr(err), errNoMachineFile) }},
		{"machine not provisioned", http.StatusNotFound, "ReadMachineTextFile", "Machine gone (MACHINE_NOT_PROVISIONED)", func(err error) bool { return errors.Is(machineErr(err), errNoMachine) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubGrok(t, func(string, map[string]any, *http.Request) *http.Response {
				return jsonReply(tc.code, connectErr(tc.detail))
			})
			err := rpc(t.Context(), tc.method, nil, nil)
			if err == nil || !tc.check(err) {
				t.Errorf("classified %v as false, want true", err)
			}
		})
	}
	// DeleteGrokAgent must also recognize expired agents past the 512-byte body snippet.
	deleted := false
	stubGrok(t, func(method string, _ map[string]any, _ *http.Request) *http.Response {
		if method == "DeleteBackgroundComposer" {
			deleted = true
			return jsonReply(http.StatusOK, `{}`)
		}
		return jsonReply(http.StatusBadRequest, connectErr("Cloud Agent has expired"))
	})
	if err := DeleteGrokAgent(t.Context(), "bc-expired"); err != nil || !deleted {
		t.Fatalf("DeleteGrokAgent(expired past snippet) = %v, deleted=%v", err, deleted)
	}
}
