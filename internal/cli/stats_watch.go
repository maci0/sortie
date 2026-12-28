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
)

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

	styled := a.styled()
	render := func(count, note string, table func(width int) []string) error {
		width, height, err := size()
		if err != nil {
			return fmt.Errorf("stats terminal size: %w", err)
		}
		if width < 2 || height < 1 {
			return nil
		}
		_, err = io.WriteString(a.Out, statsFrame(count, note, table(width), width, height, styled))
		return err
	}
	if err = render("", "", func(int) []string { return []string{"Waiting for Linux metrics..."} }); err != nil {
		return err
	}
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
		samples := make(map[string][len(statKeys)]uint64, len(sessions))
		err = statsRound(ctx, pool, sessions, func(id, raw string, sampleErr error) error {
			if sampleErr == nil {
				if fields, err := parseStats(raw); err == nil {
					samples[id] = fields
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if err = render(plural(len(sessions), "session"), warning, func(width int) []string {
			return statsRows(sessions, samples, width)
		}); err != nil {
			return err
		}
		if err = a.sleep(ctx, time.Second); err != nil {
			return err
		}
	}
}

// statsRows is the dashboard table. A session without a sample has a note in place of readings.
func statsRows(sessions []*session.Session, samples map[string][len(statKeys)]uint64, width int) []string {
	if len(sessions) == 0 {
		return []string{"No saved sessions"}
	}
	t := table{head: []string{"ID", "NAME", "CPU", "RAM", "DISK", "RX", "TX", "NOTE"}, right: []int{2, 3, 4, 5, 6}, optional: []int{1, 7}, spare: []int{6, 5, 4, 3}}
	for _, s := range sessions {
		f, ok := samples[s.ID]
		if !ok {
			t.add(s.ID, s.Name, "", "", "", "", "", "no data")
			continue
		}
		t.add(slices.Concat([]string{s.ID, s.Name}, statsCells(f), []string{""})...)
	}
	var b strings.Builder
	_ = t.write(&b, false, width-1) // a strings.Builder does not fail
	return strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	n := 0
	for i := range s {
		if n == max {
			return s[:i]
		}
		n++
	}
	return s
}

// statsFrame draws a title, the note, or a blank line where height allows, and the rows that fit. The first
// row is the table's header.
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
	headers := []int{0, len(lines)}
	lines = append(lines, rows[:fit]...)

	var frame strings.Builder
	frame.WriteString(statsHome)
	for i, line := range lines {
		if i > 0 {
			frame.WriteString("\r\n")
		}
		line = truncateRunes(line, width-1)
		if styled && len(rows) > 1 && slices.Contains(headers, i) {
			line = paint(styleBold, line)
		}
		frame.WriteString(line + statsClearLine)
	}
	frame.WriteString(statsClearRest)
	return frame.String()
}
