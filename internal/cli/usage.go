package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strconv"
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
		"Show Grok agent token, cache, and launch/follow-up overhead; uses CURSOR_API_KEY when set, else estimates from the conversation. --watch prints deltas.",
		"usage --watch worker", "read_only", []schemaArg{
			idArg,
			{Name: "--all", Short: "-a", Type: "boolean", Description: "read all saved sessions"},
			{Name: "--watch", Type: "boolean", Description: "keep reading every minute and print the change since the previous reading"},
		},
		str("id"), boolean("delta"), str("source"),
		integer("cache_read_tokens"), integer("cache_write_tokens"), integer("input_tokens"), integer("output_tokens"), integer("total_tokens"),
		schemaField{Name: "cache_hit_percent", Type: "number", Nullable: true},
		integer("model_steps"), integer("followups"), integer("launch_tokens"), integer("followup_tokens"))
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
				return a.emitUsage(id, false, u)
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
		if err := a.emitUsage(s.ID, delta, out); err != nil {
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
	return a.watchReadableSessions(ctx, !watch, usageWatchInterval, func(sessions []*session.Session) (bool, error) {
		failed := false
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
			if err := a.emitUsage(s.ID, ok, out); err != nil {
				return failed, err
			}
			previous[s.ID] = u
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
	ID               string   `json:"id"`
	Delta            bool     `json:"delta"`
	Source           string   `json:"source"`
	CacheReadTokens  uint64   `json:"cache_read_tokens"`
	CacheWriteTokens uint64   `json:"cache_write_tokens"`
	InputTokens      uint64   `json:"input_tokens"`
	OutputTokens     uint64   `json:"output_tokens"`
	TotalTokens      uint64   `json:"total_tokens"`
	CacheHitPercent  *float64 `json:"cache_hit_percent"`
	ModelSteps       uint64   `json:"model_steps"`
	Followups        uint64   `json:"followups"`
	LaunchTokens     uint64   `json:"launch_tokens"`
	FollowupTokens   uint64   `json:"followup_tokens"`
}

func (a *App) emitUsage(id string, delta bool, u backend.Usage) error {
	hit := usageHitPercent(u)
	out := usageOutput{
		ID: id, Delta: delta, Source: u.Source,
		CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens,
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, TotalTokens: u.TotalTokens,
		CacheHitPercent: hit,
		ModelSteps:      u.ModelSteps, Followups: u.Followups,
		LaunchTokens: u.LaunchTokens, FollowupTokens: u.FollowupTokens,
	}
	if a.json {
		return a.emit(out)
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
		CacheReadTokens:  subCount(newer.CacheReadTokens, older.CacheReadTokens),
		CacheWriteTokens: subCount(newer.CacheWriteTokens, older.CacheWriteTokens),
		InputTokens:      subCount(newer.InputTokens, older.InputTokens),
		OutputTokens:     subCount(newer.OutputTokens, older.OutputTokens),
		TotalTokens:      subCount(newer.TotalTokens, older.TotalTokens),
		Source:           newer.Source,
		ModelSteps:       subCount(newer.ModelSteps, older.ModelSteps),
		Followups:        subCount(newer.Followups, older.Followups),
		LaunchTokens:     subCount(newer.LaunchTokens, older.LaunchTokens),
		FollowupTokens:   subCount(newer.FollowupTokens, older.FollowupTokens),
	}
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

func formatUsage(u backend.Usage) string {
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
