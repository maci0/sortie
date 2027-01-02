package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

// wakeRecorder is a backend whose Wake records the session and fails with errs[ID].
type wakeRecorder struct {
	backend.Backend
	woken chan string
	errs  map[string]error
}

func (w wakeRecorder) Wake(_ context.Context, s *session.Session) error {
	w.woken <- s.ID
	return w.errs[s.ID]
}

func recordWakes(t *testing.T) wakeRecorder {
	t.Helper()
	w := wakeRecorder{woken: make(chan string, 100), errs: map[string]error{}}
	old := wakeBackendFor
	wakeBackendFor = func(s *session.Session) (backend.Backend, error) {
		if s.Backend != "grok" {
			return nil, errors.New("not a cloud session")
		}
		return w, nil
	}
	t.Cleanup(func() { wakeBackendFor = old })
	return w
}

func (w wakeRecorder) take() []string {
	var ids []string
	for len(w.woken) > 0 {
		ids = append(ids, <-w.woken)
	}
	slices.Sort(ids)
	return ids
}

func saveGrok(t *testing.T, store session.Store, id, name string, noHold bool) {
	t.Helper()
	if err := store.Save(&session.Session{ID: id, Name: name, Backend: "grok", Agent: "bc-" + id, Profile: "shell", NoHold: noHold, Created: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
}

func TestServiceRunFollowsStore(t *testing.T) {
	const first, held, second = "20270101-100000", "20270101-100001", "20270101-100002"
	store := session.Store{Dir: t.TempDir()}
	saveGrok(t, store, first, "", true)
	saveGrok(t, store, held, "", false)
	if err := store.Save(&session.Session{ID: "20270101-100003", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", User: "u", Profile: "shell"}); err != nil {
		t.Fatal(err)
	}
	w := recordWakes(t)
	stop := errors.New("stop")
	polls := 0
	var log bytes.Buffer
	a := &App{Store: store, Err: &log, Sleep: func(_ context.Context, d time.Duration) error {
		if d > 5*time.Minute || d < 4*time.Minute {
			t.Errorf("slept %s, want about the default interval", d)
		}
		polls++
		want := [][]string{{first}, {first, second}, {first, second}, {second}, nil}[polls-1]
		if got := w.take(); !slices.Equal(got, want) {
			t.Errorf("poll %d woke %q, want %q", polls, got, want)
		}
		switch polls {
		case 1: // a launch is picked up
			saveGrok(t, store, second, "", true)
			w.errs[second] = errors.New("no\nmachine")
		case 3: // a removal is not an error, and a recovery is logged
			delete(w.errs, second)
			return store.Remove(first)
		case 4:
			return store.Remove(second)
		case 5:
			return stop
		}
		return nil
	}}
	if err := a.dispatch(t.Context(), []string{"service", "run"}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	want := "==> keeping 1 Grok VM awake, polled every 5m0s\n" +
		"==> keeping 2 Grok VMs awake, polled every 5m0s\n" +
		"warning: " + second + ": keepalive failed: no machine\n" + // failed twice, logged once
		"==> keeping 1 Grok VM awake, polled every 5m0s\n" +
		"==> " + second + ": awake again\n" +
		"==> keeping 0 Grok VMs awake, polled every 5m0s\n"
	if log.String() != want {
		t.Errorf("log:\n%s\nwant:\n%s", &log, want)
	}
}

func TestServiceRunNamedSessions(t *testing.T) {
	const old, replacement, other = "20270101-100000", "20270101-100001", "20270101-100002"
	store := session.Store{Dir: t.TempDir()}
	saveGrok(t, store, old, "web", false)
	saveGrok(t, store, other, "", true)
	w := recordWakes(t)
	stop := errors.New("stop")
	polls := 0
	var log bytes.Buffer
	a := &App{Store: store, Err: &log, Sleep: func(context.Context, time.Duration) error {
		polls++
		want := [][]string{{old}, nil, {replacement}}[polls-1]
		if got := w.take(); !slices.Equal(got, want) {
			t.Errorf("poll %d woke %q, want %q", polls, got, want)
		}
		switch polls {
		case 1:
			return store.Remove(old)
		case 2:
			saveGrok(t, store, replacement, "web", false)
			return nil
		}
		return stop
	}}
	if err := a.dispatch(t.Context(), []string{"service", "run", "--interval=3m", "web"}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if got := strings.Count(log.String(), "web: no saved Grok session"); got != 1 {
		t.Errorf("missing name logged %d times: %s", got, &log)
	}
}

func TestServiceRunSurvivesUnreadableSession(t *testing.T) {
	const id = "20270101-100000"
	store := session.Store{Dir: t.TempDir()}
	saveGrok(t, store, id, "", true)
	if err := os.WriteFile(filepath.Join(store.Dir, "20270101-100001.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := recordWakes(t)
	stop := errors.New("stop")
	polls := 0
	var log bytes.Buffer
	a := &App{Store: store, Err: &log, Sleep: func(context.Context, time.Duration) error {
		if polls++; polls == 2 {
			return stop
		}
		return nil
	}}
	if err := a.dispatch(t.Context(), []string{"service", "run"}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if got := w.take(); !slices.Equal(got, []string{id, id}) || strings.Count(log.String(), "corrupt") != 1 {
		t.Errorf("woke %q, log %s", got, &log)
	}
}

func TestServiceUsage(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	wantUsage(t, a, "service", "expected service install, uninstall, status or run")
	wantUsage(t, a, "service instal", `did you mean "install"?`)
	wantUsage(t, a, "service status web", "service status takes no arguments")
	wantUsage(t, a, "service status --interval=5m", "--interval belongs to service install or run")
	wantUsage(t, a, "service run --interval=0s", "--interval expects a positive duration")
	wantUsage(t, a, "service install a/b", "invalid session id or name")
}

func TestServiceConfig(t *testing.T) {
	const exe, stateHome = `/path with spaces/sortie%"$\<&`, `/state/"%$`
	args := []string{"service", "run", "--interval=3m0s", "web"}
	for _, tc := range []struct {
		manager serviceManager
		want    []string
	}{
		{systemdService{}, []string{
			`ExecStart=:/bin/sh -c "exec \"$@\"" sortie-keepalive "/path with spaces/sortie%%\"$\\<&" "service" "run" "--interval=3m0s" "web"` + "\n",
			`Environment="XDG_STATE_HOME=/state/\"%%$"` + "\n",
			"Restart=on-failure\n", "SuccessExitStatus=130\n", "RestartPreventExitStatus=2\n", "WantedBy=default.target\n",
		}},
		{launchdService{logFile: "/log"}, []string{
			`<array><string>/path with spaces/sortie%&#34;$\&lt;&amp;</string><string>service</string><string>run</string><string>--interval=3m0s</string><string>web</string></array>`,
			`<key>XDG_STATE_HOME</key><string>/state/&#34;%$</string>`, `<key>StandardErrorPath</key><string>/log</string>`, `<key>KeepAlive</key><true/>`,
		}},
		{taskService{logFile: `C:\a & b\keepalive.log`}, []string{
			`<Arguments>--headless &#34;/path with spaces/sortie%&#34;$\&lt;&amp;&#34; service run &#34;--log=C:\a &amp; b\keepalive.log&#34; --interval=3m0s web</Arguments>`,
			`<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>`, `<Interval>PT1M</Interval>`, `<LogonType>InteractiveToken</LogonType>`,
		}},
	} {
		config, state := tc.manager.config(exe, stateHome, args)
		for _, want := range append(tc.want, state, serviceMarker) {
			if !strings.Contains(config, want) {
				t.Errorf("%T lacks %q:\n%s", tc.manager, want, config)
			}
		}
		if _, ok := tc.manager.(systemdService); !ok {
			for d := xml.NewDecoder(strings.NewReader(config)); ; {
				if _, err := d.Token(); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					t.Fatalf("%T: %v", tc.manager, err)
				}
			}
		}
	}
}

func TestServiceRunLog(t *testing.T) {
	recordWakes(t)
	stop := errors.New("stop")
	log := filepath.Join(t.TempDir(), "log")
	for range 2 {
		a := &App{Store: session.Store{Dir: t.TempDir()}, Sleep: func(context.Context, time.Duration) error { return stop }}
		if err := a.dispatch(t.Context(), []string{"service", "run", "--log", log}); !errors.Is(err, stop) {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(log); err != nil || strings.Count(string(b), "keeping 0 Grok VMs awake") != 2 {
		t.Fatalf("log = %q, %v", b, err)
	}
}

// TestServiceInstall runs every service manager with fake commands, which append their arguments to a file.
func TestServiceInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake commands are shell scripts; scripts/e2e covers the scheduled task")
	}
	const record = "printf '%s\\n' \"$*\" >> \"$HOME/calls\"\n"
	for _, tc := range []struct {
		goos, fail string            // fail is the argument for which the commands fail
		commands   map[string]string // without the recording of calls
		install    []string          // what the first install runs, in order
		foreign    string            // where to put a configuration of somebody else
	}{
		{"linux", "restart", map[string]string{
			"systemctl": "case \"$2\" in show) echo active;; esac\n",
			"loginctl":  "echo no\n",
		}, []string{"daemon-reload", "enable", "restart", "show"}, ".config/systemd/user/" + systemdUnit},
		{"darwin", "bootstrap", map[string]string{
			"launchctl": "case \"$1\" in bootstrap) : > \"$HOME/loaded\";; bootout) rm \"$HOME/loaded\";; print) [ -e \"$HOME/loaded\" ] && echo \"	state = ${SORTIE_TEST_STATE:-running}\";; esac\n",
		}, []string{"print", "enable", "bootstrap", "print"}, "Library/LaunchAgents/" + launchdLabel + ".plist"},
		{"windows", "Start-ScheduledTask", map[string]string{
			"powershell.exe": "case \"$*\" in *Register-*) printf '%s' \"$SORTIE_TASK_XML\" > \"$HOME/task\";; *Unregister-*) rm \"$HOME/task\";; *Export-*) [ ! -e \"$HOME/task\" ] || cat \"$HOME/task\";; *State*) echo Running;; esac\n",
		}, []string{"Export-", "Register-ScheduledTask", "Start-ScheduledTask", ".State"}, "task"},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			old := serviceOS
			serviceOS = tc.goos
			t.Cleanup(func() { serviceOS = old })
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("XDG_STATE_HOME", "")
			t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
			for name, body := range tc.commands {
				body = "#!/bin/sh\n" + record + body + "case \"$*\" in *\"${SORTIE_TEST_FAIL:-none}\"*) echo 'no manager' >&2; exit 1;; esac\n"
				if tc.goos == "darwin" { // print tells by its exit status whether the agent is loaded
					body = strings.Replace(body, "[ -e \"$HOME/loaded\" ] &&", "[ -e \"$HOME/loaded\" ] || exit 113;", 1)
				}
				if err := os.WriteFile(filepath.Join(home, name), []byte(body), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			calls := func() string {
				b, _ := os.ReadFile(filepath.Join(home, "calls"))
				_ = os.Remove(filepath.Join(home, "calls"))
				return string(b)
			}
			recordWakes(t)
			store := session.Store{Dir: filepath.Join(home, "state", "sortie")}
			saveGrok(t, store, "20270101-100000", "web", false)
			var out, errb bytes.Buffer
			a := &App{Store: store, Out: &out, Err: &errb}
			run := func(args ...string) error {
				out.Reset()
				errb.Reset()
				return a.dispatch(t.Context(), append([]string{"service"}, args...))
			}
			installed := func() string {
				m, err := a.serviceManager()
				if err != nil {
					t.Fatal(err)
				}
				config, err := m.installed(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				return config
			}

			if err := run("status"); err != nil || out.String() != "service not installed\n" {
				t.Fatalf("status before install: %q, %v", &out, err)
			}
			t.Setenv("SORTIE_TEST_FAIL", tc.fail)
			if err := run("install"); err == nil || !strings.Contains(err.Error(), "no manager") {
				t.Fatalf("failed install = %v", err)
			}
			t.Setenv("SORTIE_TEST_FAIL", "")
			if got := installed(); got != "" {
				t.Fatalf("a failed install left %s", got)
			}
			if tc.goos != "windows" { // a manager that answers nothing at all
				t.Setenv("SORTIE_TEST_FAIL", " ")
				if err := run("install"); err == nil || installed() != "" {
					t.Fatalf("install without a manager = %v, left %q", err, installed())
				}
				t.Setenv("SORTIE_TEST_FAIL", "")
			}

			calls()
			if err := run("install"); err != nil || out.String() != "service active\n" || !strings.Contains(errb.String(), "log: ") {
				t.Fatalf("install: %q, %q, %v", &out, &errb, err)
			}
			if got := strings.Contains(errb.String(), "enable-linger"); got != (tc.goos == "linux") {
				t.Errorf("linger hint shown: %v", got)
			}
			rest := calls()
			for _, want := range tc.install {
				_, after, ok := strings.Cut(rest, want)
				if !ok {
					t.Fatalf("install did not run %q in order, rest %q", want, rest)
				}
				rest = after
			}
			if err := run("install", "missing"); !errors.As(err, new(session.NotFoundError)) {
				t.Fatalf("install of a missing session = %v", err)
			}
			// Installing again replaces the sessions and the interval.
			if err := run("install", "--interval=3m", "--git-login", "web"); err != nil {
				t.Fatalf("second install: %v", err)
			}
			if got := installed(); !strings.Contains(got, "--interval=3m0s") || !strings.Contains(got, "--git-login") || !strings.Contains(got, "web") {
				t.Fatalf("after the second install: %s", got)
			}
			if tc.goos != "windows" {
				other := &App{Store: session.Store{Dir: filepath.Join(home, "other", "sortie")}}
				if err := other.serviceInstall(t.Context(), time.Minute, false, nil); err == nil || !strings.Contains(err.Error(), "different state directory") {
					t.Fatalf("install for another state directory = %v", err)
				}
			}

			if tc.goos == "darwin" {
				for state, want := range map[string]string{"xpcproxy": "active", "spawn scheduled": "spawn scheduled"} {
					t.Setenv("SORTIE_TEST_STATE", state)
					if err := run("status"); err != nil || out.String() != "service "+want+"\n" {
						t.Errorf("status while %s: %q, %v", state, &out, err)
					}
				}
				t.Setenv("SORTIE_TEST_STATE", "")
			}
			a.json = true
			if err := run("status"); err != nil {
				t.Fatal(err)
			}
			a.json = false
			var doc map[string]json.RawMessage
			if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			if got, want := keys(doc), fieldNames(schemaFor(t, "service").OutputFields); !slices.Equal(got, want) || string(doc["state"]) != `"active"` {
				t.Errorf("status = %s, schema declares %v", &out, want)
			}

			for range 2 {
				if err := run("uninstall"); err != nil || out.String() != "service not installed\n" {
					t.Fatalf("uninstall: %q, %v", &out, err)
				}
			}
			if err := os.WriteFile(filepath.Join(home, tc.foreign), []byte("somebody else's"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{"install", "uninstall", "status"} {
				if err := run(action); err == nil || !strings.Contains(err.Error(), "did not write it") {
					t.Errorf("%s with a foreign service = %v", action, err)
				}
			}
			if b, err := os.ReadFile(filepath.Join(home, tc.foreign)); err != nil || string(b) != "somebody else's" {
				t.Errorf("foreign service changed: %q, %v", b, err)
			}
		})
	}
	t.Run("state_home_on_windows", func(t *testing.T) {
		old := serviceOS
		serviceOS = "windows"
		t.Cleanup(func() { serviceOS = old })
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		if err := (&App{}).dispatch(t.Context(), []string{"service", "install"}); err == nil || !strings.Contains(err.Error(), "XDG_STATE_HOME") {
			t.Fatalf("install = %v", err)
		}
	})
}
