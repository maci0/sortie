package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	timelineUp   = "━" // launched
	timelineIdle = "─" // launching, or after the workload ended
	timelineTick = "╵"

	timelineSince    = 24 * time.Hour
	timelineMinGraph = 24
	timelineRows     = 3 // height of the graph below the sessions
)

// Columns of the timeline table.
const (
	timelineID = iota
	timelineName
	timelineBackend
	timelineProfile
	timelineStart
	timelineGraph
	timelineReady
	timelineLasted
	timelineResult
)

func init() {
	code := integer("exit_code")
	code.Nullable = true
	fields := []schemaField{str("id"), optStr("name"), str("backend"), str("profile"), str("start"), optStr("ready"), optStr("end"), str("state"), code}
	addCommand((*App).timeline, "timeline [--since DUR] [ID]",
		"Draw when sessions launched, ran and ended, from local lifecycle records. On a terminal, a thin line is the launch or the time after the workload ended, and a thick line the time between. READY is how long the machine took to connect. An open session has not been removed, but its machine may be gone. Times are UTC.",
		"timeline --since 6h", "read_only",
		[]schemaArg{
			{Name: "--since", Type: "duration", Default: "24h", Description: "show sessions of the last DUR; with ID, the whole session unless set"},
			{Name: "ID", Type: "string", Description: "optional session ID or name; after removal, only the numeric ID"},
		},
		schemaField{Name: "items", Type: "array", Items: &schemaItems{Type: "object", Fields: fields}}, integer("max_ready"))
}

// lifeline is one session as its lifecycle records tell it.
type lifeline struct {
	id, name, backend, profile string
	start, ready, last         time.Time
	ended                      bool        // last is the end
	up                         []time.Time // when the workload began and ended, in turns
	state                      string      // open, exited, removed, failed, "timed out" or unknown
	code                       *int
}

// add applies the next record of the session.
func (l *lifeline) add(e event, t time.Time) {
	if t.Before(l.last) { // the clock went back
		t = l.last
	}
	running := len(l.up)%2 == 1
	switch e.Action {
	case "setup":
		if l.ready.IsZero() {
			l.ready = t
		}
	case "started", "start", "restart", "resume":
		l.state, l.code = "", nil
		if !running {
			l.up = append(l.up, t)
		}
	case "exited", "stop", "pause", "timed_out", "launch_failed", "removed":
		if running {
			l.up = append(l.up, t)
		}
		switch e.Action {
		case "exited":
			l.state, l.code = "exited", e.Code
		case "timed_out":
			l.state, l.code = "timed out", nil
		case "launch_failed":
			l.state, l.ended = "failed", true
		case "removed":
			l.ended = true
			if l.state == "" {
				l.state = "removed"
			}
		}
	default:
		if l.ended {
			return
		}
	}
	l.last = t
}

// result is the state as text, with the exit status of the workload.
func (l *lifeline) result() string {
	if l.code != nil {
		return fmt.Sprintf("%s %d", l.state, *l.code)
	}
	return l.state
}

// upBetween reports whether the workload ran at some time from a until b.
func (l *lifeline) upBetween(a, b time.Time) bool {
	for i := 0; i < len(l.up); i += 2 {
		end := l.last
		if i+1 < len(l.up) {
			end = l.up[i+1]
		}
		if l.up[i].Before(b) && !end.Before(a) {
			return true
		}
	}
	return false
}

// lifelines reads the records of all sessions, or of session id, in the order they began.
func (a *App) lifelines(id string, now time.Time) ([]*lifeline, error) {
	dir := filepath.Join(a.Store.Dir, "events")
	files, err := os.ReadDir(dir) // named by time
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	byID := map[string]*lifeline{}
	var all []*lifeline
	for _, entry := range files {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		e, t, ok, err := a.readEvent(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		// A usage reading can come long after the session.
		if !ok || id != "" && id != e.ID || e.Action == "usage" {
			continue
		}
		l := byID[e.ID]
		if l == nil {
			l = &lifeline{id: e.ID, backend: e.Backend, profile: e.Profile, start: t, last: t}
			byID[e.ID] = l
			all = append(all, l)
		}
		l.add(e, t)
	}
	saved, err := a.Store.List()
	if err != nil {
		if len(saved) == 0 {
			return nil, err
		}
		a.writeErrLocked(unreadable(err) + "\n")
	}
	for _, s := range saved {
		l := byID[s.ID]
		if l == nil {
			continue
		}
		l.name = s.Name
		if !l.ended {
			if now.After(l.last) {
				l.last = now
			}
			if l.state == "" {
				l.state = "open"
			}
		}
	}
	for _, l := range all {
		if l.state == "" { // neither saved nor removed
			l.state = "unknown"
		}
	}
	return all, nil
}

// readyCounts is the most sessions that were ready at once in each of n equal parts of the time between from and to.
func readyCounts(lines []*lifeline, from, to time.Time, n int) []int {
	type step struct {
		at    time.Time
		delta int
	}
	var steps []step
	for _, l := range lines {
		if !l.ready.IsZero() && l.last.After(l.ready) && l.last.After(from) {
			steps = append(steps, step{l.ready, 1}, step{l.last, -1})
		}
	}
	slices.SortFunc(steps, func(a, b step) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}
		return a.delta - b.delta // one that ends makes room for the next
	})
	counts := make([]int, n)
	count, next := 0, 0
	for i := range counts {
		begin, end := timelineAt(from, to, i, n), timelineAt(from, to, i+1, n)
		for ; next < len(steps) && !steps[next].at.After(begin); next++ {
			count += steps[next].delta
		}
		counts[i] = count
		for ; next < len(steps) && steps[next].at.Before(end); next++ {
			count += steps[next].delta
			counts[i] = max(counts[i], count)
		}
	}
	return counts
}

// timelineAt is the time at which column i of n begins.
func timelineAt(from, to time.Time, i, n int) time.Time {
	return from.Add(time.Duration(float64(to.Sub(from)) * float64(i) / float64(n)))
}

// timelineColumn is the column of n that t falls in.
func timelineColumn(from, to, t time.Time, n int) int {
	if !to.After(from) {
		return 0
	}
	return min(max(int(float64(t.Sub(from))/float64(to.Sub(from))*float64(n)), 0), n-1)
}

func (a *App) timeline(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("timeline", flag.ContinueOnError)
	since := durationFlag(fs, "since", timelineSince, "lookback")
	ids, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if *since <= 0 {
		return usageErrf("--since expects a positive duration")
	}
	if len(ids) > 1 {
		return usageErrf("timeline takes at most one ID or name")
	}
	id := ""
	if len(ids) == 1 {
		if id, err = a.localID(ctx, ids[0]); err != nil {
			return err
		}
	}
	now := a.now().UTC()
	all, err := a.lifelines(id, now)
	if err != nil {
		return err
	}
	from, to := now.Add(-*since), now
	if id != "" && !flagWasSet(fs, "since") && len(all) > 0 {
		from, to = all[0].start, all[0].last
	}
	all = slices.DeleteFunc(all, func(l *lifeline) bool { return l.last.Before(from) })
	most := slices.Max(readyCounts(all, from, to, 1))
	if a.json {
		return a.emit(map[string]any{"items": timelineItems(all), "max_ready": most})
	}
	if len(all) == 0 {
		a.note("no recorded sessions")
		return nil
	}
	if from.Before(all[0].start) { // no empty time before the first session
		from = all[0].start
	}
	t := timelineTable(all)
	width := a.outWidth()
	columns := 0
	if width > 0 {
		columns = fitTimeline(&t, width-1) // the last column stays free: some terminals wrap there
	}
	if columns == 0 {
		t.hide = append(t.hide, timelineGraph)
		return a.printTable(&t)
	}
	graphs := drawsGraphs()
	for i, l := range all {
		t.rows[i][timelineGraph] = l.draw(from, to, columns, graphs)
	}
	if err := a.printTable(&t); err != nil {
		return err
	}
	_, err = fmt.Fprint(a.Out, timelineFooter(&t, all, from, to, now, columns, a.styled(), graphs))
	return err
}

func timelineItems(all []*lifeline) []map[string]any {
	items := make([]map[string]any, len(all))
	for i, l := range all {
		var ready, end *string
		if !l.ready.IsZero() {
			ready = optional(l.ready.UTC().Format(time.RFC3339Nano))
		}
		if l.ended {
			end = optional(l.last.UTC().Format(time.RFC3339Nano))
		}
		items[i] = map[string]any{
			"id": l.id, "name": optional(l.name), "backend": l.backend, "profile": l.profile,
			"start": l.start.UTC().Format(time.RFC3339Nano), "ready": ready, "end": end,
			"state": strings.ReplaceAll(l.state, " ", "_"), "exit_code": l.code,
		}
	}
	return items
}

// timelineTable is one row per session, without the drawing.
func timelineTable(all []*lifeline) table {
	t := table{
		head:     []string{"ID", "NAME", "BACKEND", "PROFILE", "START", "TIMELINE", "READY", "LASTED", "RESULT"},
		right:    []int{timelineReady, timelineLasted},
		state:    []int{timelineResult},
		optional: []int{timelineName, timelineReady},
		paint: map[int]func([]string, string) string{timelineGraph: func(row []string, cell string) string {
			return paintTimeline(cell, row[timelineResult])
		}},
	}
	for _, l := range all {
		ready, lasted := "", ""
		if !l.ready.IsZero() {
			ready = spanText(l.ready.Sub(l.start))
		}
		if l.state != "unknown" {
			lasted = spanText(l.last.Sub(l.start))
		}
		t.add(l.id, l.name, l.backend, l.profile, l.start.UTC().Format(time.RFC3339), "", ready, lasted, l.result())
	}
	return t
}

// spanText shows a duration to the second below an hour, then in its two largest units.
func spanText(d time.Duration) string {
	if d < time.Hour {
		return d.Round(time.Second).String()
	}
	return ageText(d)
}

// fitTimeline hides columns until the drawing takes half of the width, and returns how wide it is, or 0 without
// room. Names, which commands accept like IDs, then stand in the column of the IDs.
func fitTimeline(t *table, width int) int {
	drawn := *t
	drawn.head = slices.Clone(t.head)
	drawn.head[timelineID] = "SESSION"
	drawn.rows = make([][]string, len(t.rows))
	for i, row := range t.rows {
		drawn.rows[i] = slices.Clone(row)
		if row[timelineName] != noValue {
			drawn.rows[i][timelineID] = row[timelineName]
		}
	}
	drawn.hide = []int{timelineName, timelineBackend, timelineStart}
	columns := 0
	for _, col := range []int{timelineProfile, timelineReady, timelineLasted} {
		rest := drawn
		rest.hide = append(slices.Clone(drawn.hide), timelineGraph)
		_, _, total := rest.layout(0)
		if columns = width - total - 2; columns >= max(timelineMinGraph, width/2) {
			break
		}
		if col != timelineLasted {
			drawn.hide = append(drawn.hide, col)
		}
	}
	if columns < timelineMinGraph {
		t.spare = []int{timelineBackend, timelineProfile, timelineName, timelineReady, timelineStart}
		return 0
	}
	*t = drawn
	return columns
}

// draw shows the session between from and to in columns characters. Even the shortest one gets a mark.
func (l *lifeline) draw(from, to time.Time, columns int, graphs bool) string {
	var b strings.Builder
	first := timelineColumn(from, to, l.start, columns)
	last := max(first, timelineColumn(from, to, l.last, columns))
	b.WriteString(strings.Repeat(" ", first))
	for i := first; i <= last; i++ {
		if l.upBetween(timelineAt(from, to, i, columns), timelineAt(from, to, i+1, columns)) {
			b.WriteString(timelineUp)
		} else {
			b.WriteString(timelineIdle)
		}
	}
	b.WriteString(strings.Repeat(" ", columns-1-last))
	if !graphs {
		return strings.NewReplacer(timelineUp, "=", timelineIdle, "-").Replace(b.String())
	}
	return b.String()
}

// paintTimeline colors the drawing of a session by its result: cyan while it is open.
func paintTimeline(cell, result string) string {
	style := stateStyle(result)
	if result == "open" {
		style = styleCyan
	}
	var b strings.Builder
	for len(cell) > 0 {
		_, size := utf8.DecodeRuneInString(cell)
		mark := cell[:size]
		part := cell[:len(cell)-len(strings.TrimLeft(cell, mark))]
		switch mark {
		case " ":
			b.WriteString(part)
		case timelineIdle, "-":
			b.WriteString(paint(styleDim, part))
		default:
			b.WriteString(paint(style, part))
		}
		cell = cell[len(part):]
	}
	return b.String()
}

// timelineFooter is what stands below the sessions: how many were ready at once, the time of day and a summary.
func timelineFooter(t *table, all []*lifeline, from, to, now time.Time, columns int, styled, graphs bool) string {
	color := func(style, s string) string {
		if styled {
			return paint(style, s)
		}
		return s
	}
	shown, widths, _ := t.layout(0)
	gutter := 0
	for _, col := range shown {
		if col == timelineGraph {
			break
		}
		gutter += widths[col] + 2
	}
	var b strings.Builder
	counts := readyCounts(all, from, to, columns)
	most := slices.Max(counts)
	if graphs && len(all) > 1 && most > 0 {
		percents := make([]int, len(counts))
		for i, n := range counts {
			percents[i] = -1
			if n > 0 {
				percents[i] = 100 * n / most
			}
		}
		b.WriteByte('\n')
		for i, bars := range graph(percents, columns, timelineRows) {
			label := ""
			if i == 0 {
				label = fmt.Sprintf("%d ready", most)
			}
			b.WriteString(color(styleDim, fmt.Sprintf("%*s", gutter-2, label)) + "  " + color(styleCyan, strings.TrimRight(bars, " ")) + "\n")
		}
	}
	b.WriteString(color(styleDim, fmt.Sprintf("%*s  %s", gutter-2, "UTC", timelineAxis(from, to, now, columns, graphs))) + "\n")
	if len(all) > 1 {
		parts := []string{plural(len(all), "session"), fmt.Sprintf("at most %d ready at once", most)}
		failed := 0
		for _, l := range all {
			if l.state == "failed" {
				failed++
			}
		}
		if failed > 0 {
			parts = append(parts, fmt.Sprintf("%d failed to launch", failed))
		}
		b.WriteString("\n" + strings.Join(parts, ", ") + "\n")
	}
	return b.String()
}

// timelineSteps are the times between two marks of the axis.
var timelineSteps = []time.Duration{
	time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second,
	time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute,
	time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour,
	24 * time.Hour, 2 * 24 * time.Hour, 7 * 24 * time.Hour, 14 * 24 * time.Hour, 28 * 24 * time.Hour, 91 * 24 * time.Hour, 364 * 24 * time.Hour,
}

// timelineAxis marks round times, each label to the right of its mark, and the present.
func timelineAxis(from, to, now time.Time, columns int, graphs bool) string {
	const room = len("|15:04:05  ")
	span := to.Sub(from)
	step := timelineSteps[len(timelineSteps)-1]
	for _, s := range timelineSteps {
		if float64(columns)*float64(s) >= float64(room)*float64(span) {
			step = s
			break
		}
	}
	mark := timelineTick
	if !graphs {
		mark = "|"
	}
	end := columns
	if to.Equal(now) {
		end -= len("  now")
	}
	var b strings.Builder
	at := 0
	for t := from.Truncate(step); t.Before(to); t = t.Add(step) {
		if t.Before(from) {
			continue
		}
		label := t.Format("15:04")
		switch {
		case t.Equal(t.Truncate(24 * time.Hour)):
			label = t.Format("Jan 2")
		case step < time.Minute:
			label = t.Format("15:04:05")
		}
		col := timelineColumn(from, to, t, columns)
		if col < at || col+1+len(label) > end {
			continue
		}
		b.WriteString(strings.Repeat(" ", col-at) + mark + label)
		at = col + 1 + len(label)
	}
	if to.Equal(now) {
		b.WriteString(strings.Repeat(" ", columns-len("now")-at) + "now")
	}
	return b.String()
}
