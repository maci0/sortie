package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/session"
	"golang.org/x/term"
)

const (
	statsEnterScreen = "\x1b[?1049h"
	statsLeaveScreen = "\x1b[?1049l"
	statsClearFrame  = "\x1b[H\x1b[2J"
)

func (a *App) statsTerminal() bool {
	terminal := os.Getenv("TERM")
	return !a.json && a.realOut && terminal != "" && terminal != "dumb" &&
		term.IsTerminal(int(os.Stdout.Fd()))
}

func statsTerminalSize() (int, int, error) {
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

	render := func(rows []string) error {
		width, height, err := size()
		if err != nil {
			return fmt.Errorf("stats terminal size: %w", err)
		}
		if width < 2 || height < 1 {
			return nil
		}
		_, err = io.WriteString(a.Out, statsFrame(rows, width, height))
		return err
	}
	if err = render([]string{"Waiting for Linux metrics..."}); err != nil {
		return err
	}
	pool := newStatsPool()
	pool.openAgent = a.openAgent
	defer pool.closeAll()
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		var rows []string
		sessions, err := targets()
		if err != nil {
			if len(sessions) == 0 {
				return err
			}
			rows = append(rows, unreadable(err))
		}
		lines := make(map[string]string, len(sessions))
		err = statsRound(ctx, pool, sessions, func(id, raw string, sampleErr error) error {
			if sampleErr == nil {
				var fields [len(statKeys)]uint64
				fields, sampleErr = parseStats(raw)
				if sampleErr == nil {
					lines[id] = statsLine(id, fields)
				}
			}
			if sampleErr != nil {
				lines[id] = id + "  stats unavailable"
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, s := range sessions {
			rows = append(rows, lines[s.ID])
		}
		if len(rows) == 0 {
			rows = append(rows, "No saved sessions")
		}
		if err = render(rows); err != nil {
			return err
		}
		if err = a.sleep(ctx, time.Second); err != nil {
			return err
		}
	}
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

func statsFrame(rows []string, width, height int) string {
	var frame strings.Builder
	frame.WriteString(statsClearFrame)
	header := "Sortie stats  |  Ctrl-C to stop"
	if hidden := len(rows) - (height - 1); hidden > 0 {
		header = fmt.Sprintf("Sortie stats  |  %d more  |  Ctrl-C to stop", hidden)
	}
	frame.WriteString(truncateRunes(header, width-1))
	for _, row := range rows[:min(len(rows), height-1)] {
		frame.WriteString("\r\n")
		frame.WriteString(truncateRunes(row, width-1))
	}
	return frame.String()
}
