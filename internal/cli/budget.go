package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

func init() {
	byBackendFields := []schemaField{
		str("backend"),
		{Name: "machine_hours", Type: "number"},
		integer("active"),
		{Name: "estimated_usd", Type: "number"},
	}
	addCommand((*App).budget, "budget [--daily-hours HOURS] [--daily-usd USD] [--max-active N]",
		"Report today's managed machine-hours and estimated USD cost (SSH sessions excluded) and optionally set local launch limits. Omitted flags keep their current limits.",
		"budget --daily-hours 24 --daily-usd 50 --max-active 4", "idempotent",
		[]schemaArg{
			{Name: "--daily-hours", Type: "number", Value: "HOURS", Description: "UTC-day machine-hour threshold, 0 disables it"},
			{Name: "--daily-usd", Type: "number", Value: "USD", Description: "UTC-day estimated USD threshold, 0 disables it"},
			{Name: "--max-active", Type: "integer", Description: "maximum active managed sessions, 0 disables it"},
		},
		str("utc_day"),
		schemaField{Name: "machine_hours", Type: "number"},
		integer("active"),
		schemaField{Name: "daily_hours", Type: "number"},
		integer("max_active"),
		schemaField{Name: "estimated_usd", Type: "number"},
		schemaField{Name: "burn_rate_usd_per_hour", Type: "number"},
		schemaField{Name: "daily_usd", Type: "number"},
		schemaField{Name: "by_backend", Type: "array", Items: &schemaItems{Type: "object", Fields: byBackendFields}})
	schemaCommands[len(schemaCommands)-1].Errors = baseErrors
}

type budgetState struct {
	DailyHours float64          `json:"daily_hours"`
	DailyUSD   float64          `json:"daily_usd,omitempty"`
	MaxActive  int              `json:"max_active"`
	Intervals  []budgetInterval `json:"intervals"`
}

type budgetInterval struct {
	ID          string    `json:"id"`
	Backend     string    `json:"backend,omitempty"`
	GPU         string    `json:"gpu,omitempty"`
	CostPerHour float64   `json:"cost_per_hour,omitempty"`
	Started     time.Time `json:"started"`
	Ended       time.Time `json:"ended"`
}

type budgetBackendSummary struct {
	Backend      string  `json:"backend"`
	MachineHours float64 `json:"machine_hours"`
	Active       int     `json:"active"`
	EstimatedUSD float64 `json:"estimated_usd"`
}

type budgetReport struct {
	Day                string                 `json:"utc_day"`
	MachineHours       float64                `json:"machine_hours"`
	Active             int                    `json:"active"`
	DailyHours         float64                `json:"daily_hours"`
	MaxActive          int                    `json:"max_active"`
	EstimatedUSD       float64                `json:"estimated_usd"`
	BurnRateUSDPerHour float64                `json:"burn_rate_usd_per_hour"`
	DailyUSD           float64                `json:"daily_usd"`
	ByBackend          []budgetBackendSummary `json:"by_backend"`
}

func budgetDay(now time.Time) time.Time { return now.UTC().Truncate(24 * time.Hour) }

func (b *budgetState) report(now time.Time) budgetReport {
	day := budgetDay(now)
	report := budgetReport{
		Day:        day.Format(time.DateOnly),
		DailyHours: b.DailyHours,
		MaxActive:  b.MaxActive,
		DailyUSD:   b.DailyUSD,
		ByBackend:  []budgetBackendSummary{},
	}
	byBackend := map[string]*budgetBackendSummary{}
	for _, interval := range b.Intervals {
		end := interval.Ended
		open := end.IsZero()
		if open {
			report.Active++
			report.BurnRateUSDPerHour += interval.CostPerHour
			end = now
		}
		start := interval.Started
		if start.Before(day) {
			start = day
		}
		if end.After(now) {
			end = now
		}
		var hours, usd float64
		if end.After(start) {
			hours = end.Sub(start).Hours()
			usd = hours * interval.CostPerHour
			report.MachineHours += hours
			report.EstimatedUSD += usd
		}
		if open || end.After(start) {
			name := cmp.Or(interval.Backend, "unknown")
			summary := byBackend[name]
			if summary == nil {
				summary = &budgetBackendSummary{Backend: name}
				byBackend[name] = summary
			}
			summary.MachineHours += hours
			summary.EstimatedUSD += usd
			if open {
				summary.Active++
			}
		}
	}
	for _, summary := range byBackend {
		report.ByBackend = append(report.ByBackend, *summary)
	}
	slices.SortFunc(report.ByBackend, func(a, b budgetBackendSummary) int {
		return strings.Compare(a.Backend, b.Backend)
	})
	return report
}

func (a *App) budget(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("budget", flag.ContinueOnError)
	daily := fs.Float64("daily-hours", 0, "")
	dailyUSD := fs.Float64("daily-usd", 0, "")
	active := fs.Int("max-active", 0, "")
	help, err := a.parseNoArgs(fs, args, "budget takes no arguments")
	if err != nil || help {
		return err
	}
	switch {
	case !validBudgetAmount(*daily):
		return usageErrf("--daily-hours expects a finite nonnegative number")
	case !validBudgetAmount(*dailyUSD):
		return usageErrf("--daily-usd expects a finite nonnegative number")
	case *active < 0:
		return usageErrf("--max-active expects a nonnegative whole number")
	}
	var report budgetReport
	if fs.NFlag() == 0 {
		if a.Store.Dir == "" {
			return errors.New("budget requires a session state directory")
		}
		b, err := readBudget(filepath.Join(a.Store.Dir, "budget", "ledger.json"))
		if err != nil {
			return fmt.Errorf("read budget: %w", textbound.RedactFSErr(err))
		}
		report = b.report(a.now().UTC())
	} else {
		err = a.withBudget(ctx, func(b *budgetState, now time.Time) (bool, error) {
			fs.Visit(func(f *flag.Flag) {
				switch f.Name {
				case "daily-hours":
					b.DailyHours = *daily
				case "daily-usd":
					b.DailyUSD = *dailyUSD
				case "max-active":
					b.MaxActive = *active
				}
			})
			report = b.report(now)
			return true, nil
		})
		if err != nil {
			return err
		}
	}
	if a.json {
		return a.emit(report)
	}
	if report.EstimatedUSD > 0 || report.BurnRateUSDPerHour > 0 || report.DailyUSD > 0 {
		if _, err = fmt.Fprintf(a.Out, "%s UTC: %.6g machine-hours, $%.2f estimated ($%.2f/hr burn), %d active\n",
			report.Day, report.MachineHours, report.EstimatedUSD, report.BurnRateUSDPerHour, report.Active); err != nil {
			return err
		}
	} else {
		if _, err = fmt.Fprintf(a.Out, "%s UTC: %.6g machine-hours, %d active\n",
			report.Day, report.MachineHours, report.Active); err != nil {
			return err
		}
	}
	if _, err = fmt.Fprintf(a.Out, "Limits (0 = disabled): %g daily machine-hours, $%.2f daily USD, %d active\n",
		report.DailyHours, report.DailyUSD, report.MaxActive); err != nil {
		return err
	}
	for _, be := range report.ByBackend {
		if be.EstimatedUSD > 0 {
			if _, err = fmt.Fprintf(a.Out, "  %s: %.6g machine-hours, $%.2f estimated, %d active\n",
				be.Backend, be.MachineHours, be.EstimatedUSD, be.Active); err != nil {
				return err
			}
		} else {
			if _, err = fmt.Fprintf(a.Out, "  %s: %.6g machine-hours, %d active\n",
				be.Backend, be.MachineHours, be.Active); err != nil {
				return err
			}
		}
	}
	return nil
}

func validBudgetAmount(v float64) bool {
	return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0) && !math.Signbit(v)
}

func validBudgetLimits(daily, dailyUSD float64, active int) bool {
	return validBudgetAmount(daily) && validBudgetAmount(dailyUSD) && active >= 0
}

func checkBudgetLimits(b *budgetState, now time.Time) error {
	report := b.report(now)
	if b.MaxActive > 0 && report.Active >= b.MaxActive {
		return fmt.Errorf("budget: active machine limit reached (%d); see sortie budget", b.MaxActive)
	}
	if b.DailyHours > 0 && report.MachineHours >= b.DailyHours {
		return fmt.Errorf("budget: UTC-day machine-hour limit reached (%g hours); see sortie budget", b.DailyHours)
	}
	if b.DailyUSD > 0 && report.EstimatedUSD >= b.DailyUSD {
		return fmt.Errorf("budget: UTC-day USD limit reached ($%.2f); see sortie budget", b.DailyUSD)
	}
	return nil
}

func (a *App) reserveBudget(ctx context.Context, s *session.Session) error {
	if s.Backend == "ssh" {
		return nil
	}
	if !session.ValidID(s.ID) {
		return errors.New("budget reservation requires a valid session ID")
	}
	if !validBudgetAmount(s.CostPerHour) {
		return errors.New("budget reservation requires a finite nonnegative cost_per_hour")
	}
	return a.withBudget(ctx, func(b *budgetState, now time.Time) (bool, error) {
		for _, interval := range b.Intervals {
			if interval.ID == s.ID && interval.Ended.IsZero() {
				return false, fmt.Errorf("budget: session %s already has an active reservation", s.ID)
			}
		}
		if err := checkBudgetLimits(b, now); err != nil {
			return false, err
		}
		b.Intervals = append(b.Intervals, budgetInterval{
			ID:          s.ID,
			Backend:     s.Backend,
			GPU:         s.GPU,
			CostPerHour: s.CostPerHour,
			Started:     now,
		})
		return true, nil
	})
}

func (a *App) updateBudgetCost(ctx context.Context, s *session.Session) error {
	if s.Backend == "ssh" {
		return nil
	}
	if !validBudgetAmount(s.CostPerHour) {
		return errors.New("budget update requires a finite nonnegative cost_per_hour")
	}
	return a.withBudget(ctx, func(b *budgetState, _ time.Time) (bool, error) {
		for i := range b.Intervals {
			interval := &b.Intervals[i]
			if interval.ID == s.ID && interval.Ended.IsZero() {
				interval.CostPerHour = s.CostPerHour
				if s.GPU != "" {
					interval.GPU = s.GPU
				}
				if s.Backend != "" {
					interval.Backend = s.Backend
				}
				return true, nil
			}
		}
		return false, nil
	})
}

func (a *App) reopenBudget(ctx context.Context, s *session.Session) error {
	if s.Backend == "ssh" {
		return nil
	}
	if !session.ValidID(s.ID) {
		return errors.New("budget reservation requires a valid session ID")
	}
	if !validBudgetAmount(s.CostPerHour) {
		return errors.New("budget reservation requires a finite nonnegative cost_per_hour")
	}
	return a.withBudget(ctx, func(b *budgetState, now time.Time) (bool, error) {
		for _, interval := range b.Intervals {
			if interval.ID == s.ID && interval.Ended.IsZero() {
				return false, nil
			}
		}
		if err := checkBudgetLimits(b, now); err != nil {
			return false, err
		}
		b.Intervals = append(b.Intervals, budgetInterval{
			ID:          s.ID,
			Backend:     s.Backend,
			GPU:         s.GPU,
			CostPerHour: s.CostPerHour,
			Started:     now,
		})
		return true, nil
	})
}

func (a *App) closeBudget(ctx context.Context, s *session.Session) error {
	if s.Backend == "ssh" {
		return nil
	}
	return a.withBudget(ctx, func(b *budgetState, now time.Time) (bool, error) {
		for i := range b.Intervals {
			interval := &b.Intervals[i]
			if interval.ID == s.ID && interval.Ended.IsZero() {
				interval.Ended = now
				if now.Before(interval.Started) {
					interval.Ended = interval.Started
				}
				return true, nil
			}
		}
		return false, nil
	})
}

func lockBudget(ctx context.Context, dir string) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	delay := 10 * time.Millisecond
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		unlock, err := tryLockBudget(dir)
		if !errors.Is(err, errOperationBusy) {
			return unlock, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if timer == nil {
			timer = time.NewTimer(delay)
		} else {
			timer.Reset(delay)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
		delay = min(delay*2, 200*time.Millisecond)
	}
}

func (a *App) withBudget(ctx context.Context, change func(*budgetState, time.Time) (bool, error)) error {
	if a.Store.Dir == "" {
		return errors.New("budget requires a session state directory")
	}
	dir := filepath.Join(a.Store.Dir, "budget")
	if err := ensureLogDir(dir); err != nil {
		return fmt.Errorf("budget directory: %w", textbound.RedactFSErr(err))
	}
	unlock, err := lockBudget(ctx, dir)
	if err != nil {
		return fmt.Errorf("lock budget: %w", textbound.RedactFSErr(err))
	}
	defer unlock()
	path := filepath.Join(dir, "ledger.json")
	b, err := readBudget(path)
	if err != nil {
		return fmt.Errorf("read budget: %w", textbound.RedactFSErr(err))
	}
	now := a.now().UTC()
	changed, err := change(&b, now)
	if err != nil || !changed {
		return err
	}
	day := budgetDay(now)
	b.Intervals = slices.DeleteFunc(b.Intervals, func(interval budgetInterval) bool {
		return !interval.Ended.IsZero() && !interval.Ended.After(day)
	})
	if err := writeMonitorJSON(path, b); err != nil {
		return fmt.Errorf("save budget: %w", textbound.RedactFSErr(err))
	}
	return nil
}

func readBudget(path string) (budgetState, error) {
	var b budgetState
	f, err := textbound.OpenNoFollowRegular(path)
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var decoded *budgetState
	if err := dec.Decode(&decoded); err != nil {
		return b, err
	}
	if decoded == nil {
		return b, errors.New("invalid budget ledger")
	}
	b = *decoded
	if err := dec.Decode(new(any)); err != io.EOF || !validBudgetLimits(b.DailyHours, b.DailyUSD, b.MaxActive) {
		return b, errors.New("invalid budget ledger")
	}
	active := make(map[string]bool)
	for _, interval := range b.Intervals {
		open := interval.Ended.IsZero()
		if !session.ValidID(interval.ID) || interval.Started.IsZero() ||
			(!open && interval.Ended.Before(interval.Started)) || (open && active[interval.ID]) ||
			!validBudgetAmount(interval.CostPerHour) || textbound.HasControl(interval.Backend) || textbound.HasControl(interval.GPU) {
			return b, errors.New("invalid budget interval")
		}
		if open {
			active[interval.ID] = true
		}
	}
	return b, nil
}
