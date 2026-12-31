package cli

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

// SGR sequences for text on a terminal. They stay within the 16-color palette, which the user's theme maps.
const (
	styleReset  = "\x1b[0m"
	styleBold   = "\x1b[1m"
	styleDim    = "\x1b[2m"
	styleRed    = "\x1b[31m"
	styleGreen  = "\x1b[32m"
	styleYellow = "\x1b[33m"
	styleCyan   = "\x1b[36m"
)

// styled reports whether text output may carry SGR sequences: stdout is a capable terminal and NO_COLOR
// (https://no-color.org) is unset or empty.
func (a *App) styled() bool {
	return os.Getenv("NO_COLOR") == "" && a.outTerminal()
}

// outTerminal reports whether text goes to a terminal that understands escape sequences.
func (a *App) outTerminal() bool {
	terminal := os.Getenv("TERM")
	return !a.json && a.realOut && terminal != "" && terminal != "dumb" && term.IsTerminal(int(os.Stdout.Fd()))
}

func paint(style, s string) string {
	if style == "" || s == "" {
		return s
	}
	return style + s + styleReset
}

// stateStyle colors a machine, workload or check state: green works, red failed, yellow needs a look.
// Other words keep the default color.
func stateStyle(state string) string {
	word, detail, _ := strings.Cut(state, " ")
	switch word {
	case "ok", "running", "ready", "succeeded", "complete", "eligible":
		return styleGreen
	case "FAIL", "failed", "refused", "gone", "down":
		return styleRed
	case "exited":
		if detail == "0" {
			return styleGreen
		}
		return styleRed
	case "warn", "unknown", "pending", "starting", "stopped", "paused", "ineligible", "draining":
		return styleYellow
	}
	return ""
}

// table is a text listing with a header row and columns two spaces apart.
type table struct {
	head  []string
	right []int // columns aligned right: numbers
	state []int // columns colored by stateStyle
	graph []int // columns of meters and graphs, colored by paintGraph
	// paint colors the cells of a column that depend on the rest of their row.
	paint map[int]func(row []string, cell string) string
	hide  []int // columns left out
	// optional columns are left out when no row has a value for them.
	optional []int
	// spare columns are left out, in this order, while the table is wider than the terminal.
	spare []int
	// min holds column widths for rows printed one at a time by printRow. They also decide which spare
	// columns fit, so that every row has the same ones.
	min  []int
	bare bool // no header row
	rows [][]string
}

// noValue stands for an absent cell.
const noValue = "-"

// add appends one row; an empty cell shows as noValue.
func (t *table) add(cells ...string) {
	for i, c := range cells {
		if c == "" {
			cells[i] = noValue
		}
	}
	t.rows = append(t.rows, cells)
}

// layout returns the columns to print on a terminal of the given width, 0 being no terminal, the width of
// every column, and what the printed ones take together.
func (t *table) layout(width int) (shown, widths []int, total int) {
	widths = make([]int, len(t.head))
	for col, name := range t.head {
		if slices.Contains(t.hide, col) || slices.Contains(t.optional, col) && !slices.ContainsFunc(t.rows, func(row []string) bool { return row[col] != noValue }) {
			continue
		}
		shown = append(shown, col)
		if !t.bare {
			widths[col] = utf8.RuneCountInString(name)
		}
		for _, row := range t.rows {
			widths[col] = max(widths[col], utf8.RuneCountInString(row[col]))
		}
	}
	if t.min != nil {
		copy(widths, t.min)
	}
	total = 2 * (len(shown) - 1)
	for _, col := range shown {
		total += widths[col]
	}
	for _, col := range t.spare {
		if i := slices.Index(shown, col); i >= 0 && width > 0 && total > width {
			shown = slices.Delete(shown, i, i+1)
			total -= widths[col] + 2
		}
	}
	return shown, widths, total
}

// write prints the table for a terminal of the given width; 0 is no terminal.
func (t *table) write(out io.Writer, styled bool, width int) error {
	var b strings.Builder
	shown, widths, _ := t.layout(width)
	line := func(row []string, color func(col int, cell string) string) {
		start := 0
		for i, col := range shown {
			cell := row[col]
			if i == len(shown)-1 && width >= start+minTextCol && start+utf8.RuneCountInString(cell) > width {
				cell = wrapTextAt(cell, start, start, width) // a long message stays in its column
			}
			start += widths[col] + 2
			pad := strings.Repeat(" ", max(0, widths[col]-utf8.RuneCountInString(cell)))
			if i > 0 {
				b.WriteString("  ")
			}
			text := cell
			if styled {
				text = color(col, cell)
			}
			switch {
			case slices.Contains(t.right, col):
				b.WriteString(pad + text)
			case i == len(shown)-1:
				b.WriteString(text)
			default:
				b.WriteString(text + pad)
			}
		}
		b.WriteByte('\n')
	}
	if !t.bare {
		line(t.head, func(_ int, name string) string { return paint(styleBold, name) })
	}
	for _, row := range t.rows {
		line(row, func(col int, cell string) string {
			switch {
			case cell == noValue:
				return paint(styleDim, cell)
			case slices.Contains(t.state, col):
				return paint(stateStyle(cell), cell)
			case slices.Contains(t.graph, col):
				return paintGraph(cell)
			case t.paint[col] != nil:
				return t.paint[col](row, cell)
			}
			return cell
		})
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func (a *App) printTable(t *table) error { return t.write(a.Out, a.styled(), a.outWidth()) }

// printRow prints one row of a stream, the first one below the header. The table needs min widths.
func (a *App) printRow(t *table, cells ...string) error {
	t.rows = nil
	t.add(cells...)
	err := a.printTable(t)
	t.bare = true
	return err
}

// outWidth is the terminal's width in columns, or 0 when text does not go to a terminal.
func (a *App) outWidth() int {
	if !a.outTerminal() {
		return 0
	}
	width, _, err := outTerminalSize()
	if err != nil {
		return 0
	}
	return width
}

// errText breaks the long lines of a message at spaces when messages go to a terminal. Redirected
// messages stay on one line each, and lines that move the cursor stay as they are.
func (a *App) errText(s string) string { return wrapLines(s, a.errWidth()-1) }

// errWidth is the width of the terminal that messages go to, or 0.
func (a *App) errWidth() int {
	out := a.Err
	if w, ok := out.(syncWriter); ok { // a fleet's launches share the parent's stderr
		out = w.w
	}
	f, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return 0
	}
	width, _, err := term.GetSize(int(f.Fd()))
	if err != nil {
		return 0
	}
	return width
}

const minWrapWidth = 40

// wrapLines indents the continuation of a line by 2 more columns than the line.
func wrapLines(s string, width int) string {
	if width < minWrapWidth {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if utf8.RuneCountInString(l) > width && !strings.ContainsAny(l, "\r\x1b") {
			lead := len(l) - len(strings.TrimLeft(l, " "))
			lines[i] = l[:lead] + wrapTextAt(l, lead, lead+2, width)
		}
	}
	return strings.Join(lines, "\n")
}

// field is one line of a details listing.
type field struct{ name, value string }

// printFields prints name and value columns, leaving out fields without a value. Values too long for the
// terminal wrap in their column. The values of machine, run and status are colored by stateStyle.
func (a *App) printFields(fields []field) error {
	fields = slices.DeleteFunc(fields, func(f field) bool { return f.value == "" })
	width := 0
	for _, f := range fields {
		width = max(width, len(f.name))
	}
	styled, columns := a.styled(), a.outWidth()
	var b strings.Builder
	for _, f := range fields {
		name, value := f.name, f.value
		if col := width + 2; columns >= col+minTextCol && utf8.RuneCountInString(value) > columns-col {
			value = wrapTextAt(value, col, col, columns)
		}
		if styled {
			name = paint(styleBold, name)
			switch f.name {
			case "machine", "run", "status":
				state, _, _ := strings.Cut(f.value, " (")
				if rest, ok := strings.CutPrefix(value, state); ok {
					value = paint(stateStyle(state), state) + rest
				}
			}
		}
		b.WriteString(name + strings.Repeat(" ", width-len(f.name)+2) + value + "\n")
	}
	_, err := io.WriteString(a.Out, b.String())
	return err
}

// printHelp prints help text, with its headings bold on a terminal: an unindented line in capitals, and the
// Usage or Example label that opens a line. A heading has a blank line above it, unlike a wrapped line.
func (a *App) printHelp(text string) {
	if width := a.outWidth(); width > 0 && width < textWidth {
		text = fitHelp(text, width)
	}
	if !a.styled() {
		fmt.Fprint(a.Out, text)
		return
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if l == "" || l[0] == ' ' {
			continue
		}
		label, _, ok := strings.Cut(l, ":")
		switch {
		case ok && slices.Contains([]string{"Usage", "Example", "Examples"}, label):
			lines[i] = paint(styleBold, label+":") + l[len(label)+1:]
		case isHeading(l) && (i == 0 || lines[i-1] == ""):
			lines[i] = paint(styleBold, l)
		}
	}
	fmt.Fprint(a.Out, strings.Join(lines, "\n"))
}

// minTextCol is the narrowest column that text wraps in.
const minTextCol = 20

// fitHelp wraps help text again for a terminal narrower than textWidth: paragraphs, and the description
// column of a list. Commands to copy keep their line.
func fitHelp(text string, width int) string {
	lines := strings.Split(text, "\n")
	var out []string
	for i := 0; i < len(lines); {
		l := lines[i]
		col := len(l) - len(strings.TrimLeft(l, " "))
		entry := col == 2
		if entry { // the description starts after the first gap
			if gap := strings.Index(l[col:], "  "); gap >= 0 {
				col += gap
				col += len(l[col:]) - len(strings.TrimLeft(l[col:], " "))
			}
		}
		if strings.HasPrefix(l, "Usage: ") && utf8.RuneCountInString(l) > width {
			out = append(out, wrapUsage(l, width))
			i++
			continue
		}
		command := strings.HasPrefix(l, "  sortie ") && col == 2 || strings.HasPrefix(l, "Example: ") || strings.HasPrefix(l, "Usage: ")
		end := i + 1
		if l != "" && !command && !(entry && col == 2) {
			for end < len(lines) && lines[end] != "" && len(lines[end])-len(strings.TrimLeft(lines[end], " ")) == col {
				end++
			}
		}
		block := lines[i:end]
		i = end
		if command || width < col+minTextCol || !slices.ContainsFunc(block, func(l string) bool { return utf8.RuneCountInString(l) > width }) {
			out = append(out, block...)
			continue
		}
		out = append(out, l[:col]+wrapTextAt(l[col:]+" "+strings.Join(block[1:], " "), col, col, width))
	}
	return strings.Join(out, "\n")
}

// wrapUsage breaks a Usage line between its alternatives, else between its bracketed groups, where those fit.
func wrapUsage(l string, width int) string {
	const label = "Usage: "
	var alternatives []string
	depth, start := 0, len(label)
	for i := start; i < len(l); i++ {
		switch l[i] {
		case '[':
			depth++
		case ']':
			depth--
		case '|':
			if depth == 0 && strings.HasPrefix(l[i-1:], " | ") {
				alternatives = append(alternatives, l[start:i+1])
				start = i + 2
			}
		}
	}
	alternatives = append(alternatives, l[start:])
	room := width - len(label)
	for i, alt := range alternatives {
		if len(alternatives) > 1 && utf8.RuneCountInString(alt) <= room {
			alternatives[i] = keepTogether(alt)
			continue
		}
		alternatives[i] = usageGroup.ReplaceAllStringFunc(alt, func(group string) string {
			if utf8.RuneCountInString(group) > room {
				return group
			}
			return keepTogether(group)
		})
	}
	return label + wrapTextAt(strings.Join(alternatives, " "), len(label), len(label), width)
}

// usageGroup is a bracketed group of a Usage line, with the groups inside it.
var usageGroup = regexp.MustCompile(`\[(?:[^\[\]]|\[[^\[\]]*\])*\]\S*`)

// isHeading reports whether l is a section heading: capitals, then an optional note in parentheses.
func isHeading(l string) bool {
	l, _, _ = strings.Cut(l, " (")
	return strings.ToUpper(l) == l && strings.ToLower(l) != l
}

// byteSize shows n with one decimal in the largest binary unit that keeps it at 1 or more.
func byteSize(n uint64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return kibSize(float64(n) / 1024)
}

var byteUnits = []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB", "ZiB"}

// scaleKiB is the divisor and unit that show n KiB as 1.0 to 1023.9.
func scaleKiB(n float64) (float64, string) {
	div, unit := 1.0, 0
	for n/div >= 1023.95 && unit < len(byteUnits)-1 { // 1023.95 would print as 1024.0
		div *= 1024
		unit++
	}
	return div, byteUnits[unit]
}

func kibSize(n float64) string {
	div, unit := scaleKiB(n)
	return fmt.Sprintf("%.1f %s", n/div, unit)
}

// usedOf shows used and total KiB in the unit of the total, as in 49.1/123.5 GiB.
func usedOf(used, total uint64) string {
	div, unit := scaleKiB(float64(total))
	return fmt.Sprintf("%.1f/%.1f %s", float64(used)/div, float64(total)/div, unit)
}

// plural is "1 pod" or "2 pods".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// groupDigits separates thousands with commas.
func groupDigits(n uint64) string {
	s := strconv.FormatUint(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
