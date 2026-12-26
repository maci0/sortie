package echo

import (
	"bytes"
	"strconv"
	"strings"
)

// width is that of the consoles.
const width = 80

// line is what is known about the line of the cursor. It follows the output just far enough to tell whether the
// cursor is at the end of a line with nothing after it.
type line struct {
	text   []byte // one byte per cell, 0 for a character that is not ASCII
	col    int
	extra  int  // cells that such characters can take in addition
	dirty  bool // something unknown can follow the cursor, on this line or below
	tail   bool // the same, but on this line only
	lost   bool // the line wrapped, so text and col are not known until the start of it or of the next one
	style  uint16
	other  bool // the alternate screen, which full-screen programs use
	saved  *line
	escape []byte // a sequence that has not ended
}

// end tells whether the cursor is at the end of the line and n plain characters fit.
func (l *line) end(n int) bool {
	return !l.dirty && !l.tail && !l.lost && l.style == 0 && !l.other && len(l.escape) == 0 && l.col == len(l.text) && l.col+l.extra+n < width
}

// before returns the character left of the cursor, or 0 for one that is not ASCII.
func (l *line) before() byte {
	if l.col == 0 || l.col > len(l.text) {
		return 0
	}
	return l.text[l.col-1]
}

func (l *line) output(p []byte) {
	for _, c := range p {
		switch {
		case len(l.escape) > 0:
			l.sequence(c)
		case c == '\x1b':
			l.escape = append(l.escape, c)
		case c == '\r':
			l.col = 0
			l.lost, l.tail = false, l.tail || l.lost
		case c == '\n':
			l.text, l.extra, l.tail = blank(l.col), 0, false
		case c == '\b':
			l.col = max(0, l.col-1)
		case c == '\t':
			l.move(min(width-1, (l.col/8+1)*8))
		case c == '\a', c == 0, c == '\x0f':
		case c < ' ', c == 0x7f:
			l.dirty = true
		case c >= 0x80 && c < 0xc0: // the rest of a character
		default:
			if c >= 0x80 {
				c = 0
				l.extra++
			}
			if l.col < len(l.text) {
				l.text[l.col] = c
			} else {
				l.text = append(l.text, c)
			}
			if l.col++; l.col+l.extra >= width {
				l.text, l.col, l.extra, l.lost = nil, 0, 0, true
			}
		}
	}
}

func blank(n int) []byte { return bytes.Repeat([]byte{' '}, n) }

func (l *line) move(col int) {
	l.col = min(max(col, 0), width-1)
	if more := l.col - len(l.text); more > 0 {
		l.text = append(l.text, blank(more)...)
	}
}

const maxSequence = 4 << 10

// sequence takes the next byte of an escape sequence.
func (l *line) sequence(c byte) {
	l.escape = append(l.escape, c)
	if len(l.escape) == 2 {
		switch c {
		case '[', ']', 'P', '_', '^', 'X', '(', ')', '*', '+', '#', '%', ' ':
			return
		case '=', '>', '\\':
		case 'c': // reset
			*l = line{}
		default:
			l.dirty = true
		}
		l.escape = nil
		return
	}
	switch kind := l.escape[1]; kind {
	case '[':
		if c < '@' || c > '~' {
			break
		}
		l.control(string(l.escape[2:len(l.escape)-1]), c)
		l.escape = nil
		return
	case ']', 'P', '_', '^', 'X': // text for the terminal, such as a title
		if c == '\a' && kind == ']' || c == '\\' && l.escape[len(l.escape)-2] == '\x1b' {
			l.escape = nil
			return
		}
	default:
		l.dirty = l.dirty || kind == '#'
		l.escape = nil
		return
	}
	if len(l.escape) > maxSequence {
		l.escape, l.dirty = nil, true
	}
}

// control follows the sequence CSI args final.
func (l *line) control(args string, final byte) {
	n, err := strconv.Atoi(args)
	if err != nil || n < 0 {
		n = 0
	}
	n = min(n, 1<<10)
	simple := args == "" || err == nil
	switch {
	case final == 'm':
		l.color(args)
	case strings.HasPrefix(args, "?") && (final == 'h' || final == 'l'):
		l.mode(args[1:], final == 'h')
	case final == 'c', final == 'n', final == 't', final == 'q', strings.HasPrefix(args, ">"):
	case !simple:
		l.dirty = true
	case final == 'C':
		l.move(l.col + max(n, 1))
	case final == 'D':
		l.move(l.col - max(n, 1))
	case final == 'G':
		l.move(max(n, 1) - 1)
	case final == 'K' && n == 0:
		l.text, l.tail = l.text[:min(l.col, len(l.text))], false
	case final == 'K' && n == 2:
		l.text, l.tail = blank(l.col), false
	case final == 'P':
		if l.col < len(l.text) {
			l.text = append(l.text[:l.col], l.text[min(l.col+max(n, 1), len(l.text)):]...)
		}
	case final == 'J' && n == 0:
		l.text, l.dirty, l.tail = l.text[:min(l.col, len(l.text))], false, false
	case final == 'J' && n == 2:
		l.text, l.dirty, l.tail = blank(l.col), false, false
	case final == 'J' && n == 3: // the scrollback
	case final == 'H' && args == "":
		l.text, l.col, l.extra, l.dirty = nil, 0, 0, true // until the screen is cleared
	default:
		l.dirty = true
	}
}

// Bits of line.style above those of the attributes 1 to 9.
const (
	foreground = 1 << 10
	background = 1 << 11
	unknown    = 1 << 12
)

func (l *line) color(args string) {
	rest, more := args, true
	next := func() (string, bool) {
		if !more {
			return "", false
		}
		var a string
		a, rest, more = strings.Cut(rest, ";")
		return a, true
	}
	for a, ok := next(); ok; a, ok = next() {
		n, err := strconv.Atoi(a)
		switch {
		case a == "" || err == nil && n == 0:
			l.style = 0
		case err != nil || n < 0:
			l.style |= unknown
		case n < 10:
			l.style |= 1 << n
		case n == 22:
			l.style &^= 1<<1 | 1<<2
		case n > 22 && n < 30:
			l.style &^= 1 << (n - 20)
		case n == 39:
			l.style &^= foreground
		case n == 49:
			l.style &^= background
		case n >= 30 && n < 38 || n >= 90 && n < 98:
			l.style |= foreground
		case n >= 40 && n < 48 || n >= 100 && n < 108:
			l.style |= background
		case n == 38, n == 48:
			if n == 38 {
				l.style |= foreground
			} else {
				l.style |= background
			}
			mode, _ := next()
			skip := 0
			switch mode {
			case "5":
				skip = 1
			case "2":
				skip = 3
			default:
				l.style |= unknown
				return
			}
			for range skip {
				if _, ok := next(); !ok {
					l.style |= unknown
					return
				}
			}
		default:
			l.style |= unknown
		}
	}
}

func (l *line) mode(args string, on bool) {
	for m := range strings.SplitSeq(args, ";") {
		switch m {
		case "47", "1047", "1049":
			if on && !l.other {
				before := *l
				before.text, before.escape = bytes.Clone(l.text), nil
				*l = line{other: true, saved: &before, escape: l.escape}
			} else if !on && l.other {
				escape := l.escape
				*l = *l.saved
				l.escape = escape
			}
		case "1", "12", "25", "1000", "1002", "1003", "1004", "1005", "1006", "1015", "2004", "2026": // keys, cursor, mouse, paste
		default:
			l.dirty = true
		}
	}
}
