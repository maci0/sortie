package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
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
	want1 := budgetReport{
		Day:          "2026-12-13",
		MachineHours: 1,
		Active:       1,
		DailyHours:   0.75,
		MaxActive:    2,
		ByBackend:    []budgetBackendSummary{{Backend: "provider", MachineHours: 1, Active: 1}},
	}
	if got := command(); !reflect.DeepEqual(got, want1) {
		t.Fatalf("open interval at UTC rollover: %+v, want %+v", got, want1)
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
	want2 := budgetReport{
		Day:          "2026-12-13",
		MachineHours: 1,
		Active:       0,
		DailyHours:   0,
		MaxActive:    2,
		ByBackend:    []budgetBackendSummary{{Backend: "provider", MachineHours: 1, Active: 0}},
	}
	if got := command("--daily-hours=0"); !reflect.DeepEqual(got, want2) {
		t.Fatalf("closed interval or partial limit update: %+v, want %+v", got, want2)
	}
	if err := a.reserveBudget(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	now = budgetDay(now).Add(24 * time.Hour)
	if got := command(); got.MachineHours != 0 || got.Active != 1 {
		t.Fatalf("daily usage should reset at midnight: %+v", got)
	}
}

func TestBudgetUSDCostLifecycleAndLegacyLedger(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	dir := t.TempDir()

	// Legacy ledger.json (no daily_usd, backend, gpu, or cost_per_hour) must still load cleanly.
	budgetDir := filepath.Join(dir, "budget")
	if err := os.MkdirAll(budgetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacyJSON := `{"daily_hours":10,"max_active":4,"intervals":[{"id":"20261213-090000","started":"2026-12-13T09:00:00Z","ended":"2026-12-13T09:30:00Z"}]}`
	if err := os.WriteFile(filepath.Join(budgetDir, "ledger.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	a := App{Store: session.Store{Dir: dir}, Now: func() time.Time { return now }, Out: &out, json: true}
	runReport := func(args ...string) budgetReport {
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

	legacy := runReport()
	if legacy.DailyHours != 10 || legacy.MaxActive != 4 || legacy.DailyUSD != 0 || legacy.MachineHours != 0.5 ||
		len(legacy.ByBackend) != 1 || legacy.ByBackend[0].Backend != "unknown" {
		t.Fatalf("legacy ledger report = %+v", legacy)
	}

	// Set --daily-usd while preserving existing limits.
	rep := runReport("--daily-usd", "2.00")
	if rep.DailyUSD != 2.0 || rep.DailyHours != 10 || rep.MaxActive != 4 {
		t.Fatalf("after --daily-usd: %+v", rep)
	}

	// Reserve a RunPod session before pricing is known, then stamp live pricing via updateBudgetCost.
	rp := &session.Session{ID: session.NewID(now), Backend: "runpod"}
	if err := a.reserveBudget(t.Context(), rp); err != nil {
		t.Fatal(err)
	}
	rp.GPU = "NVIDIA GeForce RTX 4090"
	rp.CostPerHour = 1.00
	if err := a.updateBudgetCost(t.Context(), rp); err != nil {
		t.Fatal(err)
	}

	// Advance 90 minutes: $1.50 estimated, $1.00/hr burn rate.
	now = now.Add(90 * time.Minute)
	rep = runReport()
	if math.Abs(rep.EstimatedUSD-1.50) > 1e-9 || math.Abs(rep.BurnRateUSDPerHour-1.00) > 1e-9 || rep.Active != 1 {
		t.Fatalf("after 90m runpod = %+v", rep)
	}
	if len(rep.ByBackend) != 2 || rep.ByBackend[0].Backend != "runpod" || rep.ByBackend[1].Backend != "unknown" ||
		math.Abs(rep.ByBackend[0].EstimatedUSD-1.50) > 1e-9 {
		t.Fatalf("by_backend = %+v", rep.ByBackend)
	}

	// Pause (closeBudget) drops burn rate to 0; resume (reopenBudget) starts a new interval.
	if err := a.closeBudget(t.Context(), rp); err != nil {
		t.Fatal(err)
	}
	rep = runReport()
	if rep.BurnRateUSDPerHour != 0 || rep.Active != 0 || math.Abs(rep.EstimatedUSD-1.50) > 1e-9 {
		t.Fatalf("after pause = %+v", rep)
	}
	if err := a.reopenBudget(t.Context(), rp); err != nil {
		t.Fatal(err)
	}
	// Reopening an already-open session is a no-op.
	if err := a.reopenBudget(t.Context(), rp); err != nil {
		t.Fatal(err)
	}

	// Advance 30 minutes -> $2.00 total, reaching the $2.00 daily USD limit.
	now = now.Add(30 * time.Minute)
	other := &session.Session{ID: session.NewID(now), Backend: "runpod", CostPerHour: 0.50}
	if err := a.reserveBudget(t.Context(), other); err == nil || !strings.Contains(err.Error(), "UTC-day USD limit reached ($2.00)") {
		t.Fatalf("daily USD rejection = %v", err)
	}
	// Closing and attempting reopenBudget also enforces the USD limit.
	if err := a.closeBudget(t.Context(), rp); err != nil {
		t.Fatal(err)
	}
	if err := a.reopenBudget(t.Context(), rp); err == nil || !strings.Contains(err.Error(), "UTC-day USD limit reached ($2.00)") {
		t.Fatalf("reopenBudget USD rejection = %v", err)
	}

	// Text mode prints USD summary and backend breakdown.
	a.json = false
	out.Reset()
	if err := a.budget(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"$2.00 estimated ($0.00/hr burn)", "$2.00 daily USD", "runpod:"} {
		if !strings.Contains(text, want) {
			t.Errorf("budget text missing %q:\n%s", want, text)
		}
	}

	// Invalid --daily-usd values fail with usageError.
	for _, bad := range []string{"-1", "-0", "NaN", "Inf"} {
		if err := a.budget(t.Context(), []string{"--daily-usd", bad}); !errors.As(err, new(usageError)) {
			t.Errorf("--daily-usd %s = %v, want usageError", bad, err)
		}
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
	dir := t.TempDir()
	a := App{Store: session.Store{Dir: dir}, Now: func() time.Time { return time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC) }}
	if err := a.reserveBudget(t.Context(), &session.Session{ID: "20261213-120000", Backend: "runpod", CostPerHour: 0.44}); err != nil {
		t.Fatal(err)
	}
	out, stderr, code := runJSON(t, session.Store{Dir: dir}, "-o", "json", "budget", "--max-active=2")
	var report map[string]json.RawMessage
	if code != 0 || stderr != "" || json.Unmarshal([]byte(out), &report) != nil {
		t.Fatalf("budget: exit %d stdout %q stderr %q", code, out, stderr)
	}
	schema := schemaFor(t, "budget")
	if got, want := keys(report), fieldNames(schema.OutputFields); !slices.Equal(got, want) {
		t.Fatalf("budget fields %v, schema declares %v", got, want)
	}
	var byBackend []map[string]json.RawMessage
	if err := json.Unmarshal(report["by_backend"], &byBackend); err != nil || len(byBackend) != 1 {
		t.Fatalf("budget by_backend = %s, err = %v", report["by_backend"], err)
	}
	var itemFields []schemaField
	for _, f := range schema.OutputFields {
		if f.Name == "by_backend" && f.Items != nil {
			itemFields = f.Items.Fields
		}
	}
	if got, want := keys(byBackend[0]), fieldNames(itemFields); !slices.Equal(got, want) {
		t.Fatalf("budget by_backend item fields %v, schema declares %v", got, want)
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
