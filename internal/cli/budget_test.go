package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestBudgetReportAndLimits(t *testing.T) {
	now := time.Date(2026, 12, 12, 23, 30, 0, 0, time.UTC)
	var out bytes.Buffer
	a := App{Store: session.Store{Dir: t.TempDir()}, Now: func() time.Time { return now }, Out: &out, json: true}
	command := func(args ...string) budgetReport {
		t.Helper()
		out.Reset()
		if err := a.budget(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		var report budgetReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	command("--daily-hours", "0.75", "--max-active", "2")
	s := &session.Session{ID: session.NewID(now), Backend: "provider"}
	if err := a.reserveBudget(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	now = now.Add(90 * time.Minute)
	if got := command(); got != (budgetReport{"2026-12-13", 1, 1, 0.75, 2}) {
		t.Fatalf("open interval at UTC rollover: %+v", got)
	}
	next := &session.Session{ID: session.NewID(now), Backend: "grok"}
	if err := a.reserveBudget(t.Context(), next); err == nil || !strings.Contains(err.Error(), "UTC-day machine-hour limit") {
		t.Fatalf("daily budget rejection: %v", err)
	}
	if err := a.closeBudget(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if err := a.closeBudget(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if err := a.reserveBudget(t.Context(), &session.Session{Backend: "ssh"}); err != nil {
		t.Fatal(err)
	}
	if got := command("--daily-hours=0"); got != (budgetReport{"2026-12-13", 1, 0, 0, 2}) {
		t.Fatalf("closed interval or partial limit update: %+v", got)
	}
	if err := a.reserveBudget(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	now = budgetDay(now).Add(24 * time.Hour)
	if got := command(); got.MachineHours != 0 || got.Active != 1 {
		t.Fatalf("daily usage should reset at midnight: %+v", got)
	}
}

func TestBudgetConcurrentAdmission(t *testing.T) {
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	a := App{Store: session.Store{Dir: t.TempDir()}, Now: func() time.Time { return now }, Out: new(bytes.Buffer)}
	if err := a.budget(t.Context(), []string{"--max-active=3"}); err != nil {
		t.Fatal(err)
	}
	const launches = 20
	var pending sync.WaitGroup
	results := make(chan error, launches)
	for i := range launches {
		pending.Go(func() {
			other := App{Store: a.Store, Now: a.Now}
			results <- other.reserveBudget(t.Context(), &session.Session{ID: session.NewID(now.Add(time.Duration(i) * time.Second)), Backend: "grok"})
		})
	}
	pending.Wait()
	close(results)
	admitted := 0
	for err := range results {
		switch {
		case err == nil:
			admitted++
		case !strings.Contains(err.Error(), "active machine limit"):
			t.Fatal(err)
		}
	}
	if admitted != 3 {
		t.Fatalf("admitted %d of %d launches, want 3", admitted, launches)
	}
	if err := a.withBudget(t.Context(), func(b *budgetState, now time.Time) (bool, error) {
		if count := b.report(now).Active; count != admitted {
			return false, fmt.Errorf("persisted %d of %d admitted launches", count, admitted)
		}
		return false, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetCommandJSONSchema(t *testing.T) {
	out, stderr, code := runJSON(t, session.Store{Dir: t.TempDir()}, "-o", "json", "budget", "--max-active=2")
	var report map[string]json.RawMessage
	if code != 0 || stderr != "" || json.Unmarshal([]byte(out), &report) != nil {
		t.Fatalf("budget: exit %d stdout %q stderr %q", code, out, stderr)
	}
	if got, want := keys(report), fieldNames(schemaFor(t, "budget").OutputFields); !slices.Equal(got, want) {
		t.Fatalf("budget fields %v, schema declares %v", got, want)
	}
}

func TestBudgetLockHonorsDeadline(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockBudget(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := lockBudget(ctx, dir); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("contended lock: %v", err)
	}
}
