package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	unit := serviceConfig(`/path with spaces/sortie%"$\<&`, serviceStateLine(`/state/"%$`), 3*time.Minute, []string{"web", "20270101-100000"})
	for _, want := range []string{
		`ExecStart=:/bin/sh -c "exec \"$@\"" sortie-keepalive "/path with spaces/sortie%%\"$\\<&" "service" "run" "--interval=3m0s" "web" "20270101-100000"` + "\n",
		`Environment="XDG_STATE_HOME=/state/\"%%$"` + "\n",
		"Restart=on-failure\n", "SuccessExitStatus=130\n", "RestartPreventExitStatus=2\n", "WantedBy=default.target\n",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
}

func TestServiceInstall(t *testing.T) {
	if runtime.GOOS != "linux" {
		a := &App{Store: session.Store{Dir: t.TempDir()}}
		if err := a.dispatch(t.Context(), []string{"service", "install"}); err == nil || !strings.Contains(err.Error(), "requires Linux with systemd") {
			t.Fatalf("install = %v", err)
		}
		return
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
	calls := filepath.Join(home, "calls")
	t.Setenv("SORTIE_TEST_CALLS", calls)
	for name, body := range map[string]string{
		"systemctl": "printf '%s\\n' \"$*\" >> \"$SORTIE_TEST_CALLS\"\ncase \"$2\" in\nshow) echo active;;\n\"$SORTIE_TEST_FAIL\") echo 'no bus' >&2; exit 1;;\nesac\n",
		"loginctl":  "echo no\n",
	} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	takeCalls := func() string {
		b, err := os.ReadFile(calls)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		_ = os.Remove(calls)
		return strings.ReplaceAll(strings.ReplaceAll(string(b), "--user ", ""), " "+serviceUnit, "")
	}
	recordWakes(t)
	store := session.Store{Dir: filepath.Join(home, "state", "sortie")}
	saveGrok(t, store, "20270101-100000", "web", false)
	var out, errb bytes.Buffer
	a := &App{Store: store, Out: &out, Err: &errb}
	path := filepath.Join(home, ".config", "systemd", "user", serviceUnit)
	run := func(args ...string) error {
		out.Reset()
		errb.Reset()
		return a.dispatch(t.Context(), append([]string{"service"}, args...))
	}

	if err := run("status"); err != nil || out.String() != "service not installed\n" || takeCalls() != "" {
		t.Fatalf("status before install: %q, %v", &out, err)
	}
	// A failed first install leaves nothing behind.
	t.Setenv("SORTIE_TEST_FAIL", "restart")
	if err := run("install"); err == nil || !strings.Contains(err.Error(), "no bus") {
		t.Fatalf("install without a bus = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unit left after a failed install: %v", err)
	}
	if got, want := takeCalls(), "daemon-reload\nenable\nrestart\ndisable --now\ndaemon-reload\n"; got != want {
		t.Fatalf("failed install ran %q, want %q", got, want)
	}
	t.Setenv("SORTIE_TEST_FAIL", "")

	const installed = "daemon-reload\nenable\nrestart\nshow --property=ActiveState --value\n"
	if err := run("install"); err != nil || out.String() != "service active\n" || !strings.Contains(errb.String(), "loginctl enable-linger") {
		t.Fatalf("install: %q, %q, %v", &out, &errb, err)
	}
	if got := takeCalls(); got != installed {
		t.Fatalf("install ran %q, want %q", got, installed)
	}
	if err := run("install", "missing"); !errors.As(err, new(session.NotFoundError)) || takeCalls() != "" {
		t.Fatalf("install of a missing session = %v", err)
	}
	// Installing again replaces the sessions and the interval.
	if err := run("install", "--interval=3m", "web"); err != nil || takeCalls() != installed {
		t.Fatalf("second install: %v", err)
	}
	if unit, err := os.ReadFile(path); err != nil || !strings.Contains(string(unit), ` "--interval=3m0s" "web"`+"\n") {
		t.Fatalf("unit after the second install: %s, %v", unit, err)
	}
	other := &App{Store: session.Store{Dir: filepath.Join(home, "other", "sortie")}}
	if err := other.serviceInstall(t.Context(), time.Minute, nil); err == nil || !strings.Contains(err.Error(), "different state directory") {
		t.Fatalf("install for another state directory = %v", err)
	}

	a.json = true
	if err := run("status"); err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got, want := keys(doc), fieldNames(schemaFor(t, "service").OutputFields); !slices.Equal(got, want) || string(doc["linger"]) != "false" || string(doc["state"]) != `"active"` {
		t.Errorf("status = %s, schema declares %v", &out, want)
	}
	a.json = false
	takeCalls()

	if err := run("uninstall"); err != nil || out.String() != "service not installed\n" {
		t.Fatalf("uninstall: %q, %v", &out, err)
	}
	if got, want := takeCalls(), "disable --now\ndaemon-reload\n"; got != want {
		t.Fatalf("uninstall ran %q, want %q", got, want)
	}
	if err := run("uninstall"); err != nil || takeCalls() != "" {
		t.Fatalf("second uninstall: %v", err)
	}
	if err := os.WriteFile(path, []byte("[Service]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"install", "uninstall", "status"} {
		if err := run(action); err == nil || !strings.Contains(err.Error(), "did not write it") {
			t.Errorf("%s with a foreign unit = %v", action, err)
		}
	}
	if got := takeCalls(); got != "" {
		t.Errorf("changed a foreign unit: %q", got)
	}
}
