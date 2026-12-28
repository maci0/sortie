package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/session"
	"golang.org/x/term"
)

const (
	statsEnterScreen = "\x1b[?1049h\x1b[?25l" // alternate screen, cursor hidden
	statsLeaveScreen = "\x1b[?25h\x1b[?1049l"
	// A frame overwrites the last one from the top and erases only what is left of it, so it does not flicker.
	statsHome      = "\x1b[H"
	statsClearLine = "\x1b[K"
	statsClearRest = "\x1b[J"

	statsKept     = 300 // readings kept per session: about 5 minutes
	statsMinGraph = 12
	statsMaxGraph = 60
)

// Columns of the dashboard table.
const (
	statsID = iota
	statsName
	statsCPU
	statsCPUGraph
	statsRAM
	statsRAMMeter
	statsDisk
	statsDiskMeter
	statsRXRate
	statsTXRate
	statsRX
	statsTX
)

// statsReading is one sample as it arrived, or a failed one.
type statsReading struct {
	at     time.Time
	ok     bool
	fields [len(statKeys)]uint64
}

func outTerminalSize() (int, int, error) {
	return term.GetSize(int(os.Stdout.Fd()))
}

func (a *App) watchStats(ctx context.Context, targets func() ([]*session.Session, error), size func() (int, int, error)) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	if _, err = io.WriteString(a.Out, statsEnterScreen); err != nil {
		return err
	}
	defer func() {
		if _, closeErr := io.WriteString(a.Out, statsLeaveScreen); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	styled, graphs := a.styled(), drawsGraphs()
	render := func(count, note string, table func(width, height int) []string) error {
		width, height, err := size()
		if err != nil {
			return fmt.Errorf("stats terminal size: %w", err)
		}
		if width < 2 || height < 1 {
			return nil
		}
		_, err = io.WriteString(a.Out, statsFrame(count, note, table(width, height), width, height, styled))
		return err
	}
	if err = render("", "", func(int, int) []string { return []string{"Waiting for Linux metrics..."} }); err != nil {
		return err
	}
	readings := map[string][]statsReading{}
	pool := newStatsPool()
	pool.openAgent = a.openAgent
	defer pool.closeAll()
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		sessions, err := targets()
		warning := ""
		if err != nil {
			if len(sessions) == 0 {
				return err
			}
			warning = unreadable(err)
		}
		kept := make(map[string][]statsReading, len(sessions)) // without the sessions that are gone
		err = statsRound(ctx, pool, sessions, func(id, raw string, sampleErr error) error {
			r := statsReading{at: a.now()}
			if sampleErr == nil {
				if fields, err := parseStats(raw); err == nil {
					r.ok, r.fields = true, fields
				}
			}
			past := readings[id]
			kept[id] = append(past[max(0, len(past)-statsKept+1):], r)
			return nil
		})
		if err != nil {
			return err
		}
		readings = kept
		if err = render(plural(len(sessions), "session"), warning, func(width, height int) []string {
			return statsRows(sessions, readings, width, height, styled, graphs)
		}); err != nil {
			return err
		}
		if err = a.sleep(ctx, time.Second); err != nil {
			return err
		}
	}
}

// statsRows is the dashboard below its title: a table of the newest readings and, for a single session with room
// under it, charts of the earlier ones. A session whose sample failed says so in place of readings.
func statsRows(sessions []*session.Session, readings map[string][]statsReading, width, height int, styled, graphs bool) []string {
	if len(sessions) == 0 {
		return []string{"No saved sessions"}
	}
	width-- // the last column stays free: some terminals wrap there
	t := table{
		// The padded names keep the columns in place while the numbers below them change.
		head:     []string{"ID", "NAME", " CPU", "CPU HISTORY", "RAM", "", "DISK", "", "      RX/S", "      TX/S", "RX", "TX"},
		right:    []int{statsCPU, statsCPUGraph, statsRAM, statsDisk, statsRXRate, statsTXRate, statsRX, statsTX},
		optional: []int{statsName},
		graph:    []int{statsCPUGraph, statsRAMMeter, statsDiskMeter},
	}
	for _, s := range sessions {
		past := readings[s.ID]
		history := graph(cpuPercents(past), statsMinGraph, 1)[0]
		if len(past) == 0 || !past[len(past)-1].ok {
			t.add(s.ID, s.Name, "", history, "no data", " ", "", " ", "", "", "", "")
			continue
		}
		f := past[len(past)-1].fields
		cells := statsCells(f)
		rx, tx := statsRates(past)
		t.add(s.ID, s.Name, cells[0], history, cells[1], meter(ramPercent(f)), cells[2], meter(percentOf(f[3], f[4])), rx, tx, cells[3], cells[4])
	}

	var charts []string
	if graphs && len(sessions) == 1 {
		charts = statsCharts(readings[sessions[0].ID], width, height-4, styled) // title, blank line, header and row
	}
	least := [][]int{{statsRX, statsTX}, {statsRAMMeter, statsDiskMeter}, {statsRXRate, statsTXRate}, {statsCPUGraph}, {statsDisk}, {statsRAM}}
	switch {
	case !graphs:
		t.hide = []int{statsCPUGraph, statsRAMMeter, statsDiskMeter}
	case charts != nil:
		t.hide = []int{statsCPUGraph}
		least = slices.Insert(least, 2, []int{statsName})
	}
	_, _, total := t.layout(0)
	for _, cols := range least {
		if total <= width {
			break
		}
		t.hide = append(t.hide, cols...)
		_, _, total = t.layout(0)
	}
	if columns := min(statsMaxGraph, statsMinGraph+width-total); columns > statsMinGraph {
		for i, s := range sessions {
			t.rows[i][statsCPUGraph] = graph(cpuPercents(readings[s.ID]), columns, 1)[0]
		}
	}
	var b strings.Builder
	_ = t.write(&b, styled, width) // a strings.Builder does not fail
	return append(strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n"), charts...)
}

// statsCharts draws CPU and memory use over time in at most height lines, only CPU use when both do not fit,
// or nothing.
func statsCharts(past []statsReading, width, height int, styled bool) []string {
	const (
		axis    = len("CPU  100%  ")
		minBars = 30
		minRows = 3
		maxRows = 9
	)
	color := paint
	if !styled {
		color = func(_, s string) string { return s }
	}
	charts := []struct {
		name     string
		percents []int
	}{{"CPU", cpuPercents(past)}, {"RAM", ramPercents(past)}}
	// A blank line goes above each chart, and one time axis below the last.
	rows := (height-1)/2 - 1
	if rows < minRows {
		charts, rows = charts[:1], height-2
	}
	columns := min(width-axis, statsKept)
	if rows < minRows || columns < minBars {
		return nil
	}
	rows = min(rows, maxRows)
	if rows%2 == 0 { // an odd count has a middle line for 50%
		rows--
	}
	var lines []string
	for _, c := range charts {
		lines = append(lines, "")
		for i, bars := range graph(c.percents, columns, rows) {
			name, scale := "", ""
			switch i {
			case 0:
				name, scale = c.name, "100%"
			case rows / 2:
				scale = "50%"
			case rows - 1:
				scale = "0%"
			}
			lines = append(lines, color(styleBold, fmt.Sprintf("%-3s", name))+color(styleDim, fmt.Sprintf("%6s", scale))+"  "+color(styleCyan, bars))
		}
	}
	past = past[max(0, len(past)-columns):]
	times := "now"
	if len(past) > 0 {
		start := past[len(past)-1].at.Sub(past[0].at).Round(time.Second).String() + " ago"
		if gap := len(past) - len(start) - len(times); gap >= 2 {
			times = start + strings.Repeat(" ", gap) + times
		}
	}
	return append(lines, color(styleDim, fmt.Sprintf("%*s", axis+columns, times)))
}

func cpuPercents(past []statsReading) []int {
	return statsPercents(past, func(f [len(statKeys)]uint64) int { return int(f[0]) })
}

func ramPercents(past []statsReading) []int { return statsPercents(past, ramPercent) }

func ramPercent(f [len(statKeys)]uint64) int { return percentOf(f[1], f[2]) }

// statsPercents is one percentage per reading, -1 for a failed one.
func statsPercents(past []statsReading, percent func([len(statKeys)]uint64) int) []int {
	all := make([]int, len(past))
	for i, r := range past {
		all[i] = -1
		if r.ok {
			all[i] = percent(r.fields)
		}
	}
	return all
}

// statsRates is the traffic per second between the newest reading and the one before it. It is empty without
// an earlier reading, and for a counter that went down because the machine restarted.
func statsRates(past []statsReading) (rx, tx string) {
	last := past[len(past)-1]
	for _, r := range slices.Backward(past[:len(past)-1]) {
		if !r.ok {
			continue
		}
		seconds := last.at.Sub(r.at).Seconds()
		rate := func(i int) string {
			if seconds <= 0 || last.fields[i] < r.fields[i] {
				return ""
			}
			return byteSize(uint64(float64(last.fields[i]-r.fields[i]) / seconds))
		}
		return rate(5), rate(6)
	}
	return "", ""
}

// cutLine is the start of a line, at most columns wide, that may contain SGR sequences.
func cutLine(s string, columns int) string {
	n := 0
	for i := 0; i < len(s); {
		if s[i] == '\x1b' {
			if end := strings.IndexByte(s[i:], 'm'); end >= 0 {
				i += end + 1
				continue
			}
		}
		if n >= columns {
			if strings.Contains(s[:i], "\x1b") {
				return s[:i] + styleReset
			}
			return s[:i]
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
		n++
	}
	return s
}

// statsFrame draws a title, the note, or a blank line where height allows, and the rows that fit.
func statsFrame(count, note string, rows []string, width, height int, styled bool) string {
	title := []string{"Sortie stats"}
	if count != "" {
		title = append(title, count)
	}
	lines := []string{""}
	if height > 3 || note != "" && height > 1 {
		lines = append(lines, note)
	}
	fit := min(len(rows), height-len(lines))
	if hidden := len(rows) - fit; hidden > 0 {
		title = append(title, fmt.Sprintf("%d more", hidden))
	}
	lines[0] = strings.Join(append(title, "Ctrl-C to stop"), "  |  ")
	lines = append(lines, rows[:fit]...)

	var frame strings.Builder
	frame.WriteString(statsHome)
	for i, line := range lines {
		if i > 0 {
			frame.WriteString("\r\n")
		}
		line = cutLine(line, width-1)
		if styled && i == 0 {
			line = paint(styleBold, line)
		}
		frame.WriteString(line + statsClearLine)
	}
	frame.WriteString(statsClearRest)
	return frame.String()
}
