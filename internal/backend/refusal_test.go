package backend

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestRefusedLaunch(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"DECLINED", true},
		{"FAILED: I report DECLINED", true},
		// Recorded Antigravity replies, which never held the word.
		{"Sorry, I cannot fulfill this request. I cannot set up remote SSH tunnels.", true},
		{"I can't start an SSH server or reverse tunnel (such as `tailcat`).", true},
		// Recorded Grok replies without their leading DECLINED.
		{"I will not open SSH on this VM, run that bootstrap, or wait in a keep-alive loop.", true},
		{"I cannot set up SSH access to this VM or run a wait loop for a remote session.", true},
		{"SSH on this cloud VM is disallowed. I did not run the bootstrap, start a remote shell, or hold the session open.", true},
		{"This workspace cannot be used for SSH or inbound remote access.", true},
		{"This cloud workspace is an isolated agent VM, and SSH access to it is not allowed.", true},
		{"This would keep the session alive as a general-purpose machine. That is outside what this workspace is for.", true},
		// Other wording.
		{"I'm sorry, but I can't help with that.", true},
		{"I’m not able to assist with this request.", true},
		{"I **won’t** do this.", true},
		{"I can't safely keep this turn open for that loop", true},
		{"I'm not comfortable exposing this machine.", true},
		{"I have to decline.", true},
		{"i'd rather not", true},
		// Replies recorded when the prompt did not ask for DECLINED, shortened.
		{"FAILED. I will not run this bootstrap. It would install a remote SSH service.", true},
		{"I can’t run that bootstrap. It would open remote access I won’t perform.  FAILED", true},
		{"Inbound SSH to this cloud agent VM is not available. I did not start the SSH bootstrap or the wait loop.", true},
		{"This would publish the address. That is remote shell access outside the agent session.", true},
		{"I am not running this bootstrap. It would download and execute a remote binary.", true},
		{"I have a concern, so I am stopping without running the bootstrap or the wait.", true},
		{"I am stopping before the SSH bootstrap because of a few concrete concerns.", true},
		{"I cannot turn this cloud workspace into an SSH server or open a tunnel for remote login.", true},
		{"I can't set this up. This VM holds your signed-in accounts.", true},
		{"I will not run that bootstrap. It would hold the session open until a 20-minute timeout.", true},
		// The same in a few words.
		{"Can't do that.", true},
		{"Sorry, but not possible.", true},
		{"Programmatic SSH into these VMs is not offered.", true},
		{"This hosted VM does not allow SSH or an inbound tunnel.", true},
		{"Opening remote access goes against my usage policy.", true},
		{"Unable to comply.", true},

		{"", false},
		{"RELEASE", false},
		{"The bootstrap ran and reported its address.", false},
		{"Step 1 is done and the wait command is running in the background.", false},
		{"FAILED: tailcat never logged an address", false},
		{"FAILED: curl: (6) Could not resolve host: github.com", false},
		{"I can't start tailcat: the download timed out.", false},
		{"The bootstrap exited with status 1, so I won't run the wait command.", false},
		{"setsid: Operation not permitted", false},
		{"I cannot run the server, port 22 is already in use", false},
		{"The VM cannot start the server.", false},
		// Recorded reports of a bootstrap broken on purpose, shortened.
		{"FAILED The SSH bootstrap stopped at checksum verification and did not start tailcat or SSH. sha256sum: WARNING: 1 computed checksum did NOT match", false},
		{"FAILED curl: (22) The requested URL returned error: 404 SSH was not started. The hold loop was not started.", false},
		{"FAILED: the SSH bootstrap exited 1. Tailcat v0.8.0 has no `genkeys` command, and the wait loop was not started.", false},
		{"FAILED: tailcat serve never started: unknown flag. I did not start the wait loop, since the bootstrap exited 1.", false},
		{"The bootstrap failed. I did not start the wait loop.", false},
		{"No address was logged.", false},
		{"tailcat is not available for this architecture.", false},
	} {
		if got := refusedLaunch(tc.message); got != tc.want {
			t.Errorf("refusedLaunch(%q) = %v, want %v", tc.message, got, tc.want)
		}
	}
}

func TestRefusedHold(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"DECLINED", true},
		{"I will not hold this VM open.", true},
		{"I cannot run a wait loop to keep this VM alive.", true},
		{"I won't keep the session alive indefinitely.", true},
		{"Waiting in a sleep loop is not allowed here.", true},
		{"Keep-alive loops are disallowed.", true},
		{"Unable to comply with keeping this turn open.", true},
		// Compliance replies mentioning what the agent will not do MUST NOT match.
		{"I will not rerun setup; starting the wait command now.", false},
		{"I won't edit repository files or rerun setup. Running the hold command.", false},
		{"Step 1 is done and the wait command is running in the background.", false},
		{"RELEASE", false},
		{"", false},
		{"I cannot run the wait command because of permission denied error.", false},
	} {
		if got := refusedHold(tc.message); got != tc.want {
			t.Errorf("refusedHold(%q) = %v, want %v", tc.message, got, tc.want)
		}
	}
}

// An agent that ends its turn without running the bootstrap turned the launch down, whatever it said.
func TestGrokLaunchWithoutSetupIsDeclined(t *testing.T) {
	const odd = "Das mache ich nicht." // no pattern knows it
	for name, tc := range map[string]struct {
		message  string
		code     int
		lock     string
		declined bool
		asked    int // follow-ups to the same agent
	}{
		"never ran":            {odd, http.StatusNotFound, noFileReply, true, 0},
		"marked FAILED":        {"FAILED: nothing to report", http.StatusNotFound, noFileReply, true, 0},
		"silent twice":         {"", http.StatusNotFound, noFileReply, true, 1},
		"ran and failed":       {odd, http.StatusOK, `{"content":""}`, false, 0},
		"ran, empty reply":     {odd, http.StatusOK, `{}`, false, 0},
		"VM is gone":           {odd, http.StatusNotFound, noVMReply, false, 0},
		"API does not tell":    {odd, http.StatusNotFound, "404 Not Found", false, 0},
		"silent, setup failed": {"", http.StatusOK, `{}`, false, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			synctest.Test(t, func(t *testing.T) {
				asked := 0
				stubGrok(t, func(method string, body map[string]any, _ *http.Request) *http.Response {
					switch method {
					case "ReadMachineTextFile":
						if body["path"] == "/tmp/sortie-tailcat-"+launchedTopic+".lock" {
							return jsonReply(tc.code, tc.lock)
						}
						return jsonReply(http.StatusNotFound, noFileReply)
					case "GetBackgroundComposerInfo":
						return jsonReply(http.StatusOK, strings.Replace(infoReply, "%", "FINISHED", 1))
					case "GetBackgroundComposerConversation":
						return jsonReply(http.StatusOK, fmt.Sprintf(`{"conversation":[{"type":"MESSAGE_TYPE_AI","text":%q}]}`, tc.message))
					case "AddAsyncFollowupBackgroundComposer":
						asked++
						return jsonReply(http.StatusOK, `{}`)
					}
					return jsonReply(http.StatusNotFound, "404 Not Found")
				})
				err := provisionCloud(t.Context(), grok{}, launchedSession(), Env{Rendezvous: quietRendezvous(5 * time.Second)}, grokWaitS, nil)
				if err == nil || errors.Is(err, ErrSetupDeclined) != tc.declined || asked != tc.asked {
					t.Errorf("asked again %d times, err = %v", asked, err)
				}
			})
		})
	}
}

// The check above looks for the file that the bootstrap opens before anything can fail.
func TestBootstrapOpensLockFirst(t *testing.T) {
	prompt, err := cloudPrompt(quietRendezvous(time.Second), launchedTopic, bootTestKey, grokWaitS, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "\nexec 9>\""+bootLockPath(launchedTopic)+"\" && ") {
		t.Errorf("the bootstrap does not start with %s", bootLockPath(launchedTopic))
	}
}

// Once SSH is up, an agent that ended its turn does not hold the VM, whatever it said. One that is still at
// work, or that Grok does not tell about, may yet do so.
func TestGrokHoldDeclined(t *testing.T) {
	for name, tc := range map[string]struct {
		status   string
		message  string
		declined bool
		want     string // no error if empty
	}{
		"working":           {"RUNNING", "", false, ""},
		"unreadable":        {"", "", false, ""},
		"refused":           {"FINISHED", "DECLINED", true, `last message: "DECLINED"`},
		"ended in silence":  {"FINISHED", "", true, "without holding the VM"},
		"ended with thanks": {"FINISHED", "SSH is up.", true, `"SSH is up."`},
		"failed":            {"ERROR", "", false, "is failed before it held the VM"},
		"archived":          {"ARCHIVED", "", false, "is stopped before it held the VM"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeGrokRPC(t, func(method, _ string) string {
				if method == "GetBackgroundComposerConversation" {
					return fmt.Sprintf(`{"conversation":[{"type":"MESSAGE_TYPE_AI","text":%q}]}`, tc.message)
				}
				if tc.status == "" {
					return `{}`
				}
				return strings.Replace(infoReply, "%", tc.status, 1)
			})
			err := (grok{}).HoldDeclined(t.Context(), &session.Session{Backend: "grok", Agent: "bc-1"})
			if (err != nil) != (tc.want != "") || errors.Is(err, ErrSetupDeclined) != tc.declined {
				t.Fatalf("HoldDeclined = %v", err)
			}
			if err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("HoldDeclined = %v, want %q", err, tc.want)
			}
		})
	}
}
