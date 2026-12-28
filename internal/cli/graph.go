package cli

import (
	"os"
	"runtime"
	"strings"
)

const (
	meterFill  = "━"
	meterTrack = "─"
	meterWidth = 10
)

var graphBars = []rune(" ▁▂▃▄▅▆▇█")

// drawsGraphs reports whether the terminal shows block and line characters. A locale with another encoding
// than UTF-8 does not, and the font of the Linux console lacks most of them.
func drawsGraphs() bool {
	if os.Getenv("TERM") == "linux" {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	for _, key := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if locale := strings.ToLower(os.Getenv(key)); locale != "" {
			return strings.Contains(locale, "utf-8") || strings.Contains(locale, "utf8")
		}
	}
	return true
}

func percentOf(used, total uint64) int {
	if total == 0 {
		return 0
	}
	return int(min(100, 100*float64(used)/float64(total)))
}

// meter is a bar of meterWidth columns filled to percent.
func meter(percent int) string {
	fill := (percent*meterWidth + 50) / 100
	return strings.Repeat(meterFill, fill) + strings.Repeat(meterTrack, meterWidth-fill)
}

// graph draws one bar per percentage in height lines of width columns, the newest at the right. A missing
// reading, below 0, leaves a gap, and 0% the lowest bar. In a single line 100% stays short of the line above.
func graph(percents []int, width, height int) []string {
	percents = percents[max(0, len(percents)-width):]
	lines := make([]string, height)
	full := 8 * height // eighths of a line
	if height == 1 {
		full = 7
	}
	for i := range lines {
		line := []rune(strings.Repeat(" ", width-len(percents)))
		below := 8 * (height - 1 - i)
		for _, p := range percents {
			fill := 0
			if p >= 0 {
				fill = max(1, (p*full+50)/100) - below
			}
			line = append(line, graphBars[min(max(fill, 0), 8)])
		}
		lines[i] = string(line)
	}
	return lines
}

// paintGraph colors a meter or a line of a graph. A meter turns yellow with one column left and red with none.
func paintGraph(cell string) string {
	bar := strings.TrimRight(cell, meterTrack)
	track := cell[len(bar):]
	style := styleCyan
	if strings.HasPrefix(bar, meterFill) {
		switch len(track) / len(meterTrack) {
		case 0:
			style = styleRed
		case 1:
			style = styleYellow
		}
	}
	return paint(style, bar) + paint(styleDim, track)
}
