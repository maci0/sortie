package backend

import (
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Grok says in the agent's status that a VM started without the environment's setup. A launch shows it
// whether or not the VM gave an address.
func TestGrokLaunchShowsStartupWarnings(t *testing.T) {
	const noBuild = `{"userFacingMessage":"No usable build for your environment, so this agent started on the default image without its setup."}`
	for name, tc := range map[string]struct {
		warnings string // "" for a status call that is refused
		address  bool
		want     string
		count    int
	}{
		"ready":     {`[` + noBuild + `]`, true, "warning: Grok reports: No usable build for your environment, so this agent started on the default image without its setup.\n", 1},
		"no VM":     {`[` + noBuild + `]`, false, "without its setup.\n", 1},
		"none":      {`[]`, true, "", 0},
		"refused":   {"", true, "", 0},
		"untrusted": {`[{"userFacingMessage":"a\u001b[31m\nwarning: b"},{"warningType":"X"}]`, true, "Grok reports: a\ufffd[31m warning: b\n", 1},
		"many":      {`[` + strings.Repeat(noBuild+",", 9) + noBuild + `]`, true, "", maxStartupWarnings},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				renamed := false
				stubGrok(t, func(method string, _ map[string]any, _ *http.Request) *http.Response {
					switch method {
					case "GetBackgroundComposerInfo":
						if tc.warnings == "" {
							return jsonReply(http.StatusForbidden, `{"code":"permission_denied"}`)
						}
						return jsonReply(http.StatusOK, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_RUNNING"},"startupWarnings":`+tc.warnings+`}}`)
					case "ReadMachineTextFile":
						if tc.address {
							return fileReply(tailcatLog)
						}
						return jsonReply(http.StatusNotFound, noVMReply)
					case "RenameBackgroundComposer":
						renamed = true
						return jsonReply(http.StatusOK, `{}`)
					}
					return jsonReply(http.StatusNotFound, "404 Not Found")
				})
				var log strings.Builder
				err := (grok{}).Provision(t.Context(), launchedSession(), Env{Rendezvous: quietRendezvous(5 * time.Second), Log: &log})
				if (err == nil) != tc.address || renamed != tc.address {
					t.Fatalf("error %v, renamed %t", err, renamed)
				}
				if !strings.Contains(log.String(), tc.want) || strings.Count(log.String(), "Grok reports") != tc.count {
					t.Errorf("log = %q, want %d of %q", log.String(), tc.count, tc.want)
				}
			})
		})
	}
}
