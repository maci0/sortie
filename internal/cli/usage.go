package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const usageWatchInterval = time.Minute

// usageOf reads one session's counters; tests replace it.
var usageOf = backend.UsageOf

func init() {
	addCommand((*App).usage,
		"usage [--watch] [ID | --all]",
		"Show Grok agent token, cache, and overhead counters or RunPod pod cost and billing. Use --watch to print changes.",
		"usage --watch worker", "read_only", []schemaArg{
			idArg,
			{Name: "--all", Short: "-a", Type: "boolean", Description: "read all saved sessions"},
			{Name: "--watch", Type: "boolean", Description: "keep reading every minute and print the change since the previous reading"},
		},
		str("id"), boolean("delta"), str("source"),
		integer("cache_read_tokens"), integer("cache_write_tokens"), integer("input_tokens"), integer("output_tokens"), integer("total_tokens"),
		schemaField{Name: "cache_hit_percent", Type: "number", Nullable: true},
		integer("model_steps"), integer("followups"), integer("launch_tokens"), integer("followup_tokens"),
		schemaField{Name: "cost_usd", Type: "number"},
		schemaField{Name: "cost_per_hour", Type: "number"},
		integer("billed_seconds"),
		schemaField{Name: "gpu_cost_usd", Type: "number"},
		schemaField{Name: "disk_cost_usd", Type: "number"},
		str("gpu"),
		integer("gpu_count"),
		schemaField{Name: "account_balance_usd", Type: "number", Nullable: true})
}

func (a *App) usage(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	watch := fs.Bool("watch", false, "watch usage")
	all := fs.Bool("all", false, "all sessions")
	fs.BoolVar(all, "a", false, "short for --all")
	ids, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if *all && len(ids) != 0 {
		return usageErrf("usage --all cannot take an ID")
	}
	if len(ids) > 1 {
		return usageErrf("usage takes at most one ID or name")
	}
	if *all {
		return a.usageAll(ctx, *watch)
	}
	if len(ids) == 1 {
		if ids[0] == "" {
			return errEmptyID
		}
		id, err := a.localID(ctx, ids[0])
		if err != nil {
			return err
		}
		s, err := a.Store.Load(id)
		if errors.As(err, new(session.NotFoundError)) {
			if *watch {
				return fmt.Errorf("session %s is removed; there is no live agent to watch", id)
			}
			if u, ok := a.lastUsage(id); ok {
				return a.emitUsage(id, false, u, true)
			}
			return err
		}
		if err != nil {
			return err
		}
		return a.usageOne(ctx, s, *watch)
	}
	s, err := a.resolve(ctx, "")
	if err != nil {
		return err
	}
	return a.usageOne(ctx, s, *watch)
}

func (a *App) usageOne(ctx context.Context, s *session.Session, watch bool) error {
	previous, havePrevious := backend.Usage{}, false
	stream := newUsageTables()
	name := max(len("NAME"), len(s.Name))
	stream.tokens.min = []int{15, name, 8, 11, 11, 7, 11, 4} // 79 columns without the name
	stream.costs.min = []int{15, name, 8, 9, 8, 9, 14}
	for {
		u, err := a.readUsage(ctx, s)
		if err != nil {
			return err
		}
		a.recordUsage(s, u)
		delta := false
		out := u
		if havePrevious {
			out, delta = usageDiff(u, previous), true
		}
		if watch && a.outWidth() > 0 {
			t, cells := stream.row(s, delta, out)
			err = a.printRow(t, cells...)
		} else {
			err = a.emitUsage(s.ID, delta, out, !watch)
		}
		if err != nil {
			return err
		}
		if !watch {
			return nil
		}
		previous, havePrevious = u, true
		if err := a.sleep(ctx, usageWatchInterval); err != nil {
			return err
		}
	}
}

func (a *App) usageAll(ctx context.Context, watch bool) error {
	previous := map[string]backend.Usage{}
	printed := false
	return a.watchReadableSessions(ctx, !watch, usageWatchInterval, func(sessions []*session.Session) (bool, error) {
		failed := false
		tables := newUsageTables()
		for _, s := range sessions {
			u, err := a.readUsage(ctx, s)
			if err != nil {
				a.writeErrLocked(fmt.Sprintf("warning: session %s: %s\n", s.ID, textbound.SingleLine(textbound.RedactHome(err.Error()))))
				failed = true
				continue
			}
			a.recordUsage(s, u)
			prev, ok := previous[s.ID]
			out := u
			if ok {
				out = usageDiff(u, prev)
			}
			if a.outWidth() > 0 {
				t, cells := tables.row(s, ok, out)
				t.add(cells...)
			} else if err := a.emitUsage(s.ID, ok, out, false); err != nil {
				return failed, err
			}
			previous[s.ID] = u
		}
		for _, t := range []*table{&tables.tokens, &tables.costs} {
			if len(t.rows) == 0 {
				continue
			}
			if printed {
				fmt.Fprintln(a.Out)
			}
			printed = true
			if err := a.printTable(t); err != nil {
				return failed, err
			}
		}
		return failed, nil
	}, "usage unavailable for one or more sessions")
}

func (a *App) readUsage(ctx context.Context, s *session.Session) (backend.Usage, error) {
	b, err := backendFor(s)
	if err != nil {
		return backend.Usage{}, err
	}
	return usageOf(ctx, b, s)
}

type usageOutput struct {
	ID                string   `json:"id"`
	Delta             bool     `json:"delta"`
	Source            string   `json:"source"`
	CacheReadTokens   uint64   `json:"cache_read_tokens"`
	CacheWriteTokens  uint64   `json:"cache_write_tokens"`
	InputTokens       uint64   `json:"input_tokens"`
	OutputTokens      uint64   `json:"output_tokens"`
	TotalTokens       uint64   `json:"total_tokens"`
	CacheHitPercent   *float64 `json:"cache_hit_percent"`
	ModelSteps        uint64   `json:"model_steps"`
	Followups         uint64   `json:"followups"`
	LaunchTokens      uint64   `json:"launch_tokens"`
	FollowupTokens    uint64   `json:"followup_tokens"`
	CostUSD           float64  `json:"cost_usd"`
	CostPerHour       float64  `json:"cost_per_hour"`
	BilledSeconds     uint64   `json:"billed_seconds"`
	GPUCostUSD        float64  `json:"gpu_cost_usd"`
	DiskCostUSD       float64  `json:"disk_cost_usd"`
	GPU               string   `json:"gpu"`
	GPUCount          int      `json:"gpu_count"`
	AccountBalanceUSD *float64 `json:"account_balance_usd"`
}

// usageTables list readings on a terminal, counters and costs apart.
type usageTables struct{ tokens, costs table }

func newUsageTables() *usageTables {
	return &usageTables{
		tokens: table{
			head:  []string{"ID", "NAME", "INPUT", "CACHE WRITE", "CACHE READ", "OUTPUT", "TOTAL", "HIT"},
			right: []int{2, 3, 4, 5, 6, 7}, optional: []int{1}, spare: []int{1},
		},
		costs: table{
			head:  []string{"ID", "NAME", "COST", "RATE", "BILLED", "BALANCE", "GPU"},
			right: []int{2, 3, 4, 5}, optional: []int{1}, spare: []int{5, 1},
		},
	}
}

// row returns the table for u and its cells. A plus marks what was added since the previous reading.
func (t *usageTables) row(s *session.Session, delta bool, u backend.Usage) (*table, []string) {
	plus := ""
	if delta {
		plus = "+"
	}
	if isCostUsage(u) {
		rate, balance, gpu := "", "", textbound.SingleLine(u.GPU)
		if u.CostPerHour > 0 {
			rate = fmt.Sprintf("$%.2f/hr", u.CostPerHour)
		}
		if u.AccountBalanceUSD != nil {
			balance = fmt.Sprintf("$%.2f", *u.AccountBalanceUSD)
		}
		gpu = strings.TrimPrefix(strings.TrimPrefix(gpu, "NVIDIA "), "GeForce ")
		if gpu != "" && u.GPUCount > 1 {
			gpu += fmt.Sprintf(" (x%d)", u.GPUCount)
		}
		return &t.costs, []string{s.ID, s.Name, fmt.Sprintf("%s$%.2f", plus, u.CostUSD), rate, plus + formatBilledDuration(u.BilledSeconds), balance, gpu}
	}
	cells := []string{s.ID, s.Name}
	for _, n := range []uint64{u.InputTokens, u.CacheWriteTokens, u.CacheReadTokens, u.OutputTokens, u.TotalTokens} {
		cells = append(cells, plus+groupDigits(n))
	}
	hit := ""
	if p := usageHitPercent(u); p != nil {
		hit = fmt.Sprintf("%.0f%%", *p)
	}
	return &t.tokens, append(cells, hit)
}

// usageSummary is a reading in a few words.
func usageSummary(u backend.Usage) string {
	if !isCostUsage(u) {
		return groupDigits(u.TotalTokens) + " tokens"
	}
	s := fmt.Sprintf("$%.2f", u.CostUSD)
	if u.CostPerHour > 0 {
		s += fmt.Sprintf(" ($%.2f/hr)", u.CostPerHour)
	}
	return s
}

// emitUsage prints one reading: as details, one counter to a line, or as one line of a stream or sweep.
func (a *App) emitUsage(id string, delta bool, u backend.Usage, details bool) error {
	hit := usageHitPercent(u)
	out := usageOutput{
		ID: id, Delta: delta, Source: u.Source,
		CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens,
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, TotalTokens: u.TotalTokens,
		CacheHitPercent: hit,
		ModelSteps:      u.ModelSteps, Followups: u.Followups,
		LaunchTokens: u.LaunchTokens, FollowupTokens: u.FollowupTokens,
		CostUSD: u.CostUSD, CostPerHour: u.CostPerHour, BilledSeconds: u.BilledSeconds,
		GPUCostUSD: u.GPUCostUSD, DiskCostUSD: u.DiskCostUSD,
		GPU: u.GPU, GPUCount: u.GPUCount, AccountBalanceUSD: u.AccountBalanceUSD,
	}
	if a.json {
		return a.emit(out)
	}
	if details {
		return a.printFields(append([]field{{"session", id}}, usageFields(u)...))
	}
	marker := ""
	if delta {
		marker = "delta "
	}
	_, err := fmt.Fprintf(a.Out, "%s  %s%s\n", id, marker, formatUsage(u))
	return err
}

func usageDiff(newer, older backend.Usage) backend.Usage {
	return backend.Usage{
		CacheReadTokens:   subCount(newer.CacheReadTokens, older.CacheReadTokens),
		CacheWriteTokens:  subCount(newer.CacheWriteTokens, older.CacheWriteTokens),
		InputTokens:       subCount(newer.InputTokens, older.InputTokens),
		OutputTokens:      subCount(newer.OutputTokens, older.OutputTokens),
		TotalTokens:       subCount(newer.TotalTokens, older.TotalTokens),
		Source:            newer.Source,
		ModelSteps:        subCount(newer.ModelSteps, older.ModelSteps),
		Followups:         subCount(newer.Followups, older.Followups),
		LaunchTokens:      subCount(newer.LaunchTokens, older.LaunchTokens),
		FollowupTokens:    subCount(newer.FollowupTokens, older.FollowupTokens),
		CostUSD:           subFloat(newer.CostUSD, older.CostUSD),
		CostPerHour:       newer.CostPerHour,
		BilledSeconds:     subCount(newer.BilledSeconds, older.BilledSeconds),
		GPUCostUSD:        subFloat(newer.GPUCostUSD, older.GPUCostUSD),
		DiskCostUSD:       subFloat(newer.DiskCostUSD, older.DiskCostUSD),
		GPU:               newer.GPU,
		GPUCount:          newer.GPUCount,
		AccountBalanceUSD: newer.AccountBalanceUSD,
	}
}

func subFloat(newer, older float64) float64 {
	if newer >= older {
		return newer - older
	}
	return 0
}

func subCount(newer, older uint64) uint64 {
	if newer >= older {
		return newer - older
	}
	return newer
}

func usageHitPercent(u backend.Usage) *float64 {
	if u.Source == backend.UsageSourceConversation {
		return nil
	}
	denom := u.CacheReadTokens + u.CacheWriteTokens + u.InputTokens
	if denom == 0 {
		return nil
	}
	p := 100 * float64(u.CacheReadTokens) / float64(denom)
	return &p
}

func isCostUsage(u backend.Usage) bool {
	if u.Source == "runpod-billing" || u.Source == "runpod-estimate" {
		return true
	}
	noTokens := u.TotalTokens == 0 && u.InputTokens == 0 && u.OutputTokens == 0 &&
		u.CacheReadTokens == 0 && u.CacheWriteTokens == 0
	hasCost := u.CostUSD > 0 || u.CostPerHour > 0 || u.BilledSeconds > 0 ||
		u.GPUCostUSD > 0 || u.DiskCostUSD > 0 || u.GPU != "" || u.GPUCount > 0 ||
		u.AccountBalanceUSD != nil
	return noTokens && hasCost
}

func formatBilledDuration(secs uint64) string {
	s := (time.Duration(secs) * time.Second).String()
	switch {
	case secs == 0:
	case secs%3600 == 0:
		s = strings.TrimSuffix(s, "0m0s")
	case secs%60 == 0:
		s = strings.TrimSuffix(s, "0s")
	}
	return s
}

func formatCostUsage(u backend.Usage) string {
	parts := []string{fmt.Sprintf("cost=$%.2f", u.CostUSD)}
	if u.CostPerHour > 0 {
		parts = append(parts, fmt.Sprintf("rate=$%.2f/hr", u.CostPerHour))
	}
	if u.GPU != "" {
		gpu := fmt.Sprintf("%q", textbound.SingleLine(u.GPU))
		if u.GPUCount > 0 {
			gpu += fmt.Sprintf("x%d", u.GPUCount)
		}
		parts = append(parts, "gpu="+gpu)
	}
	if u.BilledSeconds > 0 {
		parts = append(parts, "billed="+formatBilledDuration(u.BilledSeconds))
	}
	if u.Source != "" {
		parts = append(parts, "source="+textbound.SingleLine(u.Source))
	}
	if u.GPUCostUSD > 0 {
		parts = append(parts, fmt.Sprintf("gpu_cost=$%.2f", u.GPUCostUSD))
	}
	if u.DiskCostUSD > 0 {
		parts = append(parts, fmt.Sprintf("disk_cost=$%.2f", u.DiskCostUSD))
	}
	if u.AccountBalanceUSD != nil {
		parts = append(parts, fmt.Sprintf("balance=$%.2f", *u.AccountBalanceUSD))
	}
	return strings.Join(parts, " ")
}

func usageFields(u backend.Usage) []field {
	usd := func(v float64, suffix string) string {
		if v <= 0 {
			return ""
		}
		return fmt.Sprintf("$%.2f%s", v, suffix)
	}
	source := field{"source", textbound.SingleLine(u.Source)}
	if isCostUsage(u) {
		gpu, billed, balance := textbound.SingleLine(u.GPU), "", ""
		if gpu != "" && u.GPUCount > 0 {
			gpu += fmt.Sprintf(" (x%d)", u.GPUCount)
		}
		if u.BilledSeconds > 0 {
			billed = formatBilledDuration(u.BilledSeconds)
		}
		if u.AccountBalanceUSD != nil {
			balance = fmt.Sprintf("$%.2f", *u.AccountBalanceUSD)
		}
		return []field{
			{"cost", fmt.Sprintf("$%.2f", u.CostUSD)}, {"rate", usd(u.CostPerHour, "/hr")}, {"billed", billed}, {"gpu", gpu},
			{"gpu cost", usd(u.GPUCostUSD, "")}, {"disk cost", usd(u.DiskCostUSD, "")}, {"balance", balance}, source,
		}
	}
	counts := []struct {
		name string
		n    uint64
		zero bool // shown at 0
	}{
		{"input", u.InputTokens, true}, {"cache write", u.CacheWriteTokens, true}, {"cache read", u.CacheReadTokens, true},
		{"output", u.OutputTokens, true}, {"total", u.TotalTokens, true},
		{"launch", u.LaunchTokens, false}, {"followups", u.FollowupTokens, false},
	}
	width := 0
	for _, c := range counts {
		width = max(width, len(groupDigits(c.n)))
	}
	var fields []field
	for _, c := range counts {
		if c.n > 0 || c.zero {
			fields = append(fields, field{c.name, fmt.Sprintf("%*s tokens", width, groupDigits(c.n))})
		}
	}
	if p := usageHitPercent(u); p != nil {
		fields = append(fields, field{"cache hit", fmt.Sprintf("%.1f%%", *p)})
	}
	if u.ModelSteps > 0 {
		fields = append(fields, field{"model steps", groupDigits(u.ModelSteps)})
	}
	if u.Followups > 0 {
		fields = append(fields, field{"turns", groupDigits(u.Followups) + " after launch"})
	}
	return append(fields, source)
}

func formatUsage(u backend.Usage) string {
	if isCostUsage(u) {
		return formatCostUsage(u)
	}
	hit := "-"
	if p := usageHitPercent(u); p != nil {
		hit = strconv.FormatFloat(*p, 'f', 1, 64) + "%"
	}
	s := fmt.Sprintf("input=%d cache_write=%d cache_read=%d output=%d total=%d hit=%s",
		u.InputTokens, u.CacheWriteTokens, u.CacheReadTokens, u.OutputTokens, u.TotalTokens, hit)
	if u.Source != "" {
		s += " source=" + u.Source
	}
	if u.ModelSteps > 0 {
		s += fmt.Sprintf(" steps=%d", u.ModelSteps)
	}
	if u.Followups > 0 || u.FollowupTokens > 0 {
		s += fmt.Sprintf(" followups=%d", u.Followups)
	}
	if u.LaunchTokens > 0 {
		s += fmt.Sprintf(" launch=%d", u.LaunchTokens)
	}
	if u.FollowupTokens > 0 {
		s += fmt.Sprintf(" followup=%d", u.FollowupTokens)
	}
	return s
}
