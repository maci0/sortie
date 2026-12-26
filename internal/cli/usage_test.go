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

func usageFixture(t *testing.T) (*App, *bytes.Buffer, *bytes.Buffer, *session.Session) {
	t.Helper()
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	a := &App{Out: out, Err: errOut, Store: session.Store{Dir: t.TempDir()}}
	s := &session.Session{ID: "1207-150000", Name: "worker", Backend: "grok", Agent: testAgent, Profile: "shell", Repo: "o/r", Branch: "main", Created: time.Now()}
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	return a, out, errOut, s
}

func stubUsageOf(t *testing.T, fn func(context.Context, backend.Backend, *session.Session) (backend.Usage, error)) {
	t.Helper()
	old := usageOf
	usageOf = fn
	t.Cleanup(func() { usageOf = old })
}

func TestUsageJSONMatchesSchemaAndOutlivesSession(t *testing.T) {
	a, out, _, s := usageFixture(t)
	readings := []backend.Usage{{
		CacheReadTokens: 70, CacheWriteTokens: 10, InputTokens: 5, OutputTokens: 15, TotalTokens: 100,
		Source: backend.UsageSourceAPI, ModelSteps: 3, Followups: 1, LaunchTokens: 60, FollowupTokens: 40,
	}}
	stubUsageOf(t, func(_ context.Context, _ backend.Backend, _ *session.Session) (backend.Usage, error) {
		return readings[0], nil
	})
	a.json = true
	if err := a.dispatch(t.Context(), []string{"usage", s.Name}); err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("usage JSON %q: %v", out, err)
	}
	if got, want := keys(doc), fieldNames(schemaFor(t, "usage").OutputFields); !slices.Equal(got, want) {
		t.Errorf("usage fields %v, schema declares %v", got, want)
	}
	var got usageOutput
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.ID != s.ID || got.Delta || got.TotalTokens != 100 ||
		got.Source != backend.UsageSourceAPI || got.ModelSteps != 3 || got.Followups != 1 || got.LaunchTokens != 60 || got.FollowupTokens != 40 ||
		got.CacheHitPercent == nil || *got.CacheHitPercent < 82.3 || *got.CacheHitPercent > 82.4 {
		t.Fatalf("usage output = %+v, %v", got, err)
	}

	// The reading stays in lifecycle records after removal and can be read by numeric ID.
	if err := a.Store.Remove(s.ID); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	readings[0] = backend.Usage{} // no live reading is possible after removal
	if err := a.dispatch(t.Context(), []string{"usage", s.ID}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.ID != s.ID || got.TotalTokens != 100 || got.Delta {
		t.Fatalf("stored usage output = %+v, %v", got, err)
	}
}

func TestUsageWatchPrintsDifferences(t *testing.T) {
	a, out, _, s := usageFixture(t)
	readings := []backend.Usage{
		{CacheReadTokens: 50, CacheWriteTokens: 5, InputTokens: 5, OutputTokens: 10, TotalTokens: 70},
		{CacheReadTokens: 150, CacheWriteTokens: 10, InputTokens: 5, OutputTokens: 20, TotalTokens: 185},
	}
	calls := 0
	stubUsageOf(t, func(_ context.Context, _ backend.Backend, _ *session.Session) (backend.Usage, error) {
		u := readings[min(calls, len(readings)-1)]
		calls++
		return u, nil
	})
	sleeps := 0
	fakeSleep(t, a, func(context.Context, time.Duration) error {
		if sleeps++; sleeps > 1 {
			return context.Canceled
		}
		return nil
	})
	err := a.dispatch(t.Context(), []string{"usage", "--watch", s.ID})
	if !errors.Is(err, context.Canceled) || calls != 2 {
		t.Fatalf("watch = %v after %d reads", err, calls)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || strings.Contains(lines[0], "delta") ||
		!strings.Contains(lines[1], "delta input=0 cache_write=5 cache_read=100 output=10 total=115 hit=95.2%") {
		t.Fatalf("watch lines = %q", lines)
	}
	u, ok := a.lastUsage(s.ID)
	if !ok || u.CacheReadTokens != 150 || u.TotalTokens != 185 {
		t.Fatalf("last usage = %+v, %v", u, ok)
	}
}

func TestUsageBackendUnavailable(t *testing.T) {
	t.Setenv("CURSOR_API_KEY", "")
	a, out, errOut, s := usageFixture(t)
	ssh := &session.Session{ID: "1207-150001", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:22", User: "u", Profile: "shell", Created: time.Now()}
	if err := a.Store.Save(ssh); err != nil {
		t.Fatal(err)
	}
	stubUsageOf(t, func(_ context.Context, b backend.Backend, s *session.Session) (backend.Usage, error) {
		return backend.UsageOf(context.Background(), b, s)
	})
	calls := 0
	a.Now = func() time.Time {
		calls++
		return time.Date(2026, 12, 25, 1, 2, calls, 0, time.UTC)
	}
	if err := a.dispatch(t.Context(), []string{"usage", s.ID}); err != nil && !strings.Contains(err.Error(), "CURSOR_API_KEY") {
		t.Fatalf("grok without key = %v", err)
	}
	out.Reset()
	err := a.dispatch(t.Context(), []string{"usage", "--all"})
	if err == nil || !strings.Contains(err.Error(), "usage unavailable") ||
		!strings.Contains(errOut.String(), "warning: session 1207-150001: usage unavailable for the ssh backend") || out.Len() != 0 {
		t.Fatalf("usage --all = stdout %q stderr %q err %v", out, errOut, err)
	}
}

func TestRemoveSavesLastUsageAndWarnsOnFailure(t *testing.T) {
	oldDelete := deleteGrokAgent
	t.Cleanup(func() { deleteGrokAgent = oldDelete })
	run := func(t *testing.T, readErr error) (*App, *bytes.Buffer, bool) {
		t.Helper()
		a, _, errOut, s := usageFixture(t)
		stubUsageOf(t, func(_ context.Context, _ backend.Backend, _ *session.Session) (backend.Usage, error) {
			if readErr != nil {
				return backend.Usage{}, readErr
			}
			return backend.Usage{CacheReadTokens: 9, InputTokens: 1, TotalTokens: 10}, nil
		})
		deleted := false
		deleteGrokAgent = func(context.Context, string) error { deleted = true; return nil }
		if err := a.removeOne(t.Context(), s, nil, true, &keySweep{}); err != nil {
			t.Fatal(err)
		}
		return a, errOut, deleted
	}
	a, errOut, deleted := run(t, nil)
	u, ok := a.lastUsage("1207-150000")
	if !deleted || !ok || u.TotalTokens != 10 || strings.Contains(errOut.String(), "warning:") {
		t.Fatalf("rm success: deleted %v usage %+v %v stderr %q", deleted, u, ok, errOut)
	}
	a, errOut, deleted = run(t, errors.New("provider down"))
	if !deleted || errOut.Len() == 0 || !strings.Contains(errOut.String(), "warning: could not read token usage for session 1207-150000: provider down") {
		t.Fatalf("rm failure: deleted %v stderr %q", deleted, errOut)
	}
	if _, ok := a.lastUsage("1207-150000"); ok {
		t.Fatal("failed reading was recorded")
	}
}

func TestUsageUsageErrors(t *testing.T) {
	a, _, _, _ := usageFixture(t)
	for _, line := range []string{"usage --all worker", "usage a b", "usage @", "usage --all @"} {
		args := strings.Fields(line)
		for i := range args {
			args[i] = strings.TrimPrefix(args[i], "@")
		}
		err := a.dispatch(t.Context(), args)
		if _, ok := errors.AsType[usageError](err); !ok {
			t.Errorf("%s = %v, want usage error", line, err)
		}
	}
}

func TestLaunchErrorRedactsUsageKey(t *testing.T) {
	const key = "cursor-secret-key-123456"
	t.Setenv("CURSOR_API_KEY", key)
	got := launchError(errors.New("usage failed with "+key), &session.Session{}, &launch{}).Error()
	if strings.Contains(got, key) || !strings.Contains(got, "[redacted]") {
		t.Fatalf("launchError = %q, want key redacted", got)
	}
}

func TestFindEventRejectsSymlinkAndOversized(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX symlinks")
	}
	dir := t.TempDir()
	events := filepath.Join(dir, "events")
	if err := os.MkdirAll(events, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "20261225-120000"
	good := `{"time":"2026-12-25T12:00:00Z","id":"` + id + `","action":"exited","exit_code":3}` + "\n"
	target := filepath.Join(dir, "outside.json")
	linkBody := `{"time":"2026-12-25T12:00:02Z","id":"` + id + `","action":"exited","exit_code":99}` + "\n"
	if err := os.WriteFile(target, []byte(linkBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(events, "20261225T120000.000000000-a.json"), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	big := `{"time":"2026-12-25T12:00:01Z","id":"` + id + `","action":"exited","exit_code":42,"pad":"` + strings.Repeat("x", maxEventBytes) + `"}`
	if err := os.WriteFile(filepath.Join(events, "20261225T120001.000000000-b.json"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(events, "20261225T120002.000000000-c.json")); err != nil {
		t.Fatal(err)
	}
	a := &App{Store: session.Store{Dir: dir}}
	if code, ok := a.lastExit(id); !ok || code != 3 {
		t.Fatalf("lastExit = (%d, %v), want (3, true)", code, ok)
	}
}

func TestSleepOrRealClock(t *testing.T) {
	a := &App{}
	wake := make(chan struct{})
	close(wake)
	if woken, err := a.sleepOr(t.Context(), time.Hour, wake); !woken || err != nil {
		t.Fatalf("closed wake: (%v, %v), want (true, nil)", woken, err)
	}
	if woken, err := a.sleepOr(t.Context(), 5*time.Millisecond, nil); woken || err != nil {
		t.Fatalf("timer elapsed: (%v, %v), want (false, nil)", woken, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if woken, err := a.sleepOr(ctx, time.Hour, nil); woken || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx: (%v, %v), want (false, context.Canceled)", woken, err)
	}
}
