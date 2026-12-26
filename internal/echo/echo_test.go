package echo

import (
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// screen is a small terminal, written without regard to line, to compare against.
type screen struct {
	cells    map[[2]int]string
	x, y     int
	style    string
	saved    *screen
	escape   string
	wrapNext bool
}

func (s *screen) Write(p []byte) (int, error) {
	for _, c := range string(p) {
		s.put(c)
	}
	return len(p), nil
}

func (s *screen) put(c rune) {
	if s.cells == nil {
		s.cells = map[[2]int]string{}
	}
	if s.escape != "" {
		s.escape += string(c)
		if strings.HasPrefix(s.escape, "\x1b]") {
			if c == '\a' {
				s.escape = ""
			}
			return
		}
		if len(s.escape) > 2 && c >= '@' && c <= '~' {
			s.control(s.escape[2:len(s.escape)-1], c)
			s.escape = ""
		}
		return
	}
	switch c {
	case '\x1b':
		s.escape = "\x1b"
	case '\r':
		s.x, s.wrapNext = 0, false
	case '\n':
		s.y++
		s.wrapNext = false
	case '\b':
		s.x, s.wrapNext = max(0, s.x-1), false
	case '\a':
	default:
		if s.wrapNext {
			s.x, s.y, s.wrapNext = 0, s.y+1, false
		}
		s.cells[[2]int{s.x, s.y}] = s.style + string(c)
		if s.x == width-1 {
			s.wrapNext = true
		} else {
			s.x++
		}
	}
}

func (s *screen) control(args string, final rune) {
	n, _ := strconv.Atoi(args)
	clear := func(gone func(x, y int) bool) {
		for at := range s.cells {
			if gone(at[0], at[1]) {
				delete(s.cells, at)
			}
		}
	}
	switch final {
	case 'm':
		if s.style = strings.TrimLeft(args, "0"); n > 21 && n < 30 { // the end of an attribute
			s.style = ""
		}
	case 'K':
		clear(func(x, y int) bool { return y == s.y && x >= s.x })
	case 'J':
		clear(func(x, y int) bool { return n == 2 || y > s.y || y == s.y && x >= s.x })
	case 'H':
		s.x, s.y, s.wrapNext = 0, 0, false
	case 'A':
		s.y, s.wrapNext = max(0, s.y-max(n, 1)), false
	case 'C':
		s.x = min(width-1, s.x+max(n, 1))
	case 'D':
		s.x, s.wrapNext = max(0, s.x-max(n, 1)), false
	case 'h':
		if s.saved == nil && args == "?1049" {
			before := *s
			*s = screen{saved: &before}
		}
	case 'l':
		if s.saved != nil && args == "?1049" {
			*s = *s.saved
		}
	}
}

func (s *screen) String() string {
	var b strings.Builder
	bottom := 0
	for at := range s.cells {
		bottom = max(bottom, at[1])
	}
	for y := range bottom + 1 {
		row := ""
		for x := range width {
			c, ok := s.cells[[2]int{x, y}]
			if !ok {
				c = " "
			}
			row += c
		}
		b.WriteString(strings.TrimRight(row, " ") + "\n")
	}
	return strings.TrimRight(b.String(), "\n") + fmt.Sprintf("\ncursor %d,%d", s.x, s.y)
}

const rtt = 200 * time.Millisecond

// session is a Terminal in front of a machine that is half of rtt away in each direction. machine returns
// what it prints for what it gets.
type session struct {
	*Terminal
	seen, want screen
	order      sync.Mutex // of the machine's input and output, which is the same on both screens
	typed      chan []byte
	shown      bytes.Buffer
}

func start(machine func(keys string) string) *session { return startAt(0, machine) }

func startAt(known time.Duration, machine func(keys string) string) *session {
	s := &session{typed: make(chan []byte, 1000)}
	s.Terminal = New(s, io.MultiWriter(&s.seen, &s.shown), known)
	go func() {
		b := make([]byte, 100)
		for {
			n, err := s.Terminal.Read(b)
			if err != nil {
				return
			}
			keys := string(b[:n])
			time.AfterFunc(rtt/2, func() {
				s.order.Lock()
				defer s.order.Unlock()
				if out := machine(keys); out != "" {
					s.answer(out)
				}
			})
		}
	}()
	return s
}

// Read is the keyboard.
func (s *session) Read(p []byte) (int, error) {
	keys, ok := <-s.typed
	if !ok {
		return 0, io.EOF
	}
	return copy(p, keys), nil
}

func (s *session) end() { close(s.typed) }

func (s *session) answer(out string) {
	time.AfterFunc(rtt/2, func() {
		s.order.Lock()
		defer s.order.Unlock()
		_, _ = s.want.Write([]byte(out))
		_, _ = s.Terminal.Write([]byte(out))
	})
}

// type_ presses a key and returns what appears before the machine can answer.
func (s *session) press(keys string) string {
	s.mu.Lock()
	s.shown.Reset()
	s.mu.Unlock()
	s.typed <- []byte(keys)
	time.Sleep(time.Millisecond)
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shown.String()
}

func (s *session) settle(t *testing.T) {
	t.Helper()
	time.Sleep(3 * patience)
	synctest.Wait()
	if s.seen.String() != s.want.String() {
		t.Fatalf("the screen shows\n%s\ninstead of\n%s", &s.seen, &s.want)
	}
}

// shell echoes like bash at the prompt "$ ".
func shell(prompt string) func(string) string {
	typed := ""
	return func(keys string) string {
		out := ""
		for _, k := range keys {
			switch {
			case k == '\r':
				out += "\r\nran " + typed + "\r\n" + prompt
				typed = ""
			case k == backspace && typed != "":
				typed = typed[:len(typed)-1]
				out += erase
			case k >= ' ' && k < backspace:
				typed += string(k)
				out += string(k)
			}
		}
		return out
	}
}

func TestKeysAppearAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := start(shell("me@host:~$ "))
		defer s.end()
		s.answer("\x1b]0;title\a\x1b[01;32mme@host\x1b[00m:\x1b[01;34m~\x1b[00m$ ")
		time.Sleep(rtt)
		if got := s.press("l"); got != "" {
			t.Errorf("the first key shows %q before any echo", got)
		}
		time.Sleep(2 * rtt)
		for _, k := range []string{"s", " ", "-", "x", "\x7f", "l"} {
			want := k
			if k == "\x7f" {
				want = erase
			}
			if got := s.press(k); got != want {
				t.Errorf("%q shows %q", k, got)
			}
		}
		s.press("\r")
		time.Sleep(2 * rtt)
		if got := s.press("p"); got != "p" {
			t.Errorf("the first key at a known prompt shows %q", got)
		}
		s.settle(t)
		if !strings.Contains(s.seen.String(), "ran ls -l\n") {
			t.Fatal(&s.seen)
		}
	})
}

// zshBlank is what zsh prints before each prompt to start on a line of its own.
var zshBlank = "\x1b[1m\x1b[7m%\x1b[27m\x1b[1m\x1b[0m" + strings.Repeat(" ", width-1) + "\r \r\r\x1b[0m\x1b[27m\x1b[24m\x1b[J"

// zsh echoes like zsh, which writes the first character of a line again with the second.
func zsh(prompt string) func(string) string {
	typed := ""
	return func(keys string) string {
		out := ""
		for _, k := range keys {
			switch {
			case k == '\r':
				out += "\x1b[?2004l\r\r\nran " + typed + "\r\n" + zshBlank + prompt + "\x1b[K\x1b[?2004h"
				typed = ""
			default:
				if len(typed) == 1 {
					out += "\b" + typed
				}
				typed += string(k)
				out += string(k)
			}
		}
		return out
	}
}

func TestFirstPrompt(t *testing.T) {
	for _, c := range []struct {
		prompt, want string
		rtt          time.Duration
	}{
		{"me@host:~$ ", "a", rtt},
		{"\x1b[?2004hroot# ", "a", rtt},
		{zshBlank + "host% \x1b[K\x1b[?2004h", "a", rtt},
		{"\x1b[32m➜\x1b[0m ~ ", "a", rtt},
		{"~ ❯ ", "a", rtt},
		{"Paßwort: ", "", rtt},
		{"密码：", "", rtt},
		{"host> ", "", 0},
		{"host> ", "", near / 2},
		{"Password: ", "", rtt},
		{"$ \x1b[31m", "", rtt},
	} {
		synctest.Test(t, func(t *testing.T) {
			s := startAt(c.rtt, func(keys string) string { return keys })
			defer s.end()
			s.answer(c.prompt)
			time.Sleep(rtt)
			if got := s.press("a"); got != c.want {
				t.Errorf("%q after %v: %q", c.prompt, c.rtt, got)
			}
			s.settle(t)
		})
	}
	synctest.Test(t, func(t *testing.T) { // what starts later is no login shell
		s := startAt(rtt, func(string) string { return "\r\nPIN> " })
		defer s.end()
		s.press("\r")
		time.Sleep(2 * rtt)
		if got := s.press("1"); got != "" {
			t.Errorf("shows %q of a secret", got)
		}
		s.settle(t)
	})
}

func TestZsh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startAt(rtt, zsh("host% "))
		defer s.end()
		s.answer(zshBlank + "host% \x1b[K\x1b[?2004h")
		for range 2 {
			time.Sleep(2 * rtt)
			for _, k := range []string{"l", "s", " ", "-", "l"} {
				if got := s.press(k); got != k {
					t.Errorf("%q shows %q", k, got)
				}
			}
			s.press("\r")
		}
		if s.settle(t); s.wrong != 0 || strings.Count(s.seen.String(), "ran ls -l\n") != 2 {
			t.Errorf("%d wrong guesses\n%s", s.wrong, &s.seen)
		}
	})
	synctest.Test(t, func(t *testing.T) { // the second key is typed before the first is echoed
		s := start(zsh("host% "))
		defer s.end()
		s.answer("host% ")
		time.Sleep(rtt)
		s.press("l")
		s.press("s")
		time.Sleep(2 * rtt)
		if got := s.press("x"); got != "x" {
			t.Errorf("shows %q", got)
		}
		if s.settle(t); s.wrong != 0 {
			t.Errorf("%d wrong guesses", s.wrong)
		}
	})
}

// The prompt differs after a change of the directory.
func TestSimilarPrompt(t *testing.T) {
	for next, want := range map[string]string{"me@host:~/src$ ": "l", "me@host:~/src# ": "", "Password for me$ ": ""} {
		synctest.Test(t, func(t *testing.T) {
			s := start(func(keys string) string {
				if keys == "\r" {
					return "\r\n" + next
				}
				return keys
			})
			defer s.end()
			s.answer("me@host:~$ ")
			time.Sleep(rtt)
			s.press("c")
			time.Sleep(2 * rtt)
			s.press("\r")
			time.Sleep(2 * rtt)
			if got := s.press("l"); got != want {
				t.Errorf("at %q: %q", next, got)
			}
			s.settle(t)
		})
	}
}

func TestPasswordDoesNotAppear(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		quiet := false
		bash := shell("$ ")
		s := start(func(keys string) string {
			if quiet {
				return ""
			}
			if quiet = strings.HasSuffix(keys, "\r"); quiet {
				return "\r\nPassword: "
			}
			return bash(keys)
		})
		defer s.end()
		s.answer("$ ")
		for _, k := range []string{"s", "u", "\r"} {
			time.Sleep(2 * rtt)
			s.press(k)
		}
		time.Sleep(2 * rtt)
		for _, k := range "Password" { // even one that looks like the prompt
			if got := s.press(string(k)); got != "" {
				t.Errorf("shows %q of a password", got)
			}
		}
		s.settle(t)
	})
}

// A program can stop the echo without a sign. What was shown then disappears.
func TestMissingEchoIsErased(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		quiet := false
		s := start(func(keys string) string {
			if quiet {
				return ""
			}
			return keys
		})
		defer s.end()
		s.press("a")
		time.Sleep(2 * rtt)
		s.press("b")
		time.Sleep(2 * rtt)
		s.order.Lock()
		quiet = true
		s.order.Unlock()
		if got := s.press("c"); got != "c" {
			t.Fatalf("shows %q", got)
		}
		s.settle(t)
		if got := s.press("d"); got != "" {
			t.Errorf("shows %q without an echo", got)
		}
	})
}

func TestNoGuessesWhereTheyCanBeWrong(t *testing.T) {
	for name, before := range map[string]string{
		"text after the cursor": "$ abcdef\b\b\b\b\b\b",
		"color":                 "$ \x1b[31m",
		"full screen":           "\x1b[?1049h\x1b[2J",
		"cursor moved up":       "one\r\ntwo\x1b[A\r",
		"end of the line":       strings.Repeat("x", width-1),
		"wrapped line":          strings.Repeat("x", width+3),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := start(func(keys string) string { return keys })
				defer s.end()
				s.answer(before)
				time.Sleep(rtt)
				for range 4 {
					if got := s.press("a"); got != "" {
						t.Errorf("shows %q", got)
					}
					time.Sleep(2 * rtt)
				}
				s.settle(t)
			})
		})
	}
}

func TestNearMachineGetsNoGuesses(t *testing.T) {
	var out bytes.Buffer
	term := New(strings.NewReader("abc"), &out, 0)
	b := make([]byte, 1)
	for _, c := range "abc" {
		if _, err := term.Read(b); err != nil {
			t.Fatal(err)
		}
		if out.Len() != int(c-'a') {
			t.Fatalf("shows %q", &out)
		}
		if _, err := term.Write(b); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLineAfterOutput(t *testing.T) {
	for out, want := range map[string]string{
		"a\tb":                              "a       b",
		"\x1b[?2004h> ":                     "> ",
		"\x1b]0;t\x1b\\$ ":                  "$ ",
		"\x1b(B$ ":                          "$ ",
		"abc\r\x1b[2C\x1b[K":                "ab",
		"abcd\x1b[3D\x1b[2P":                "ad",
		"\x1b[H\x1b[2J\x1b[3J$ ":            "$ ",
		"\x1b[Hold\x1b[J":                   "old",
		"é ":                                "\x00 ",
		"\x1b[?1049hvim\x1b[?1049l$ ":       "$ ",
		strings.Repeat("x", 200) + "\r\n$ ": "$ ",
		zshBlank + "$ ":                     "$ ",
		"old\r\x1b[K$ ":                     "$ ",
		"\x1b[1;31mred\x1b[22;39m$ ":        "red$ ",
		"\x1b[38;5;1mred\x1b[m$ ":           "red$ ",
	} {
		var l line
		l.output([]byte(out))
		if string(l.text) != want || l.dirty || l.tail || l.lost || l.style != 0 || l.other || len(l.escape) != 0 {
			t.Errorf("%q: %q, %+v", out, l.text, l)
		}
	}
	for _, out := range []string{strings.Repeat("x", 200) + "\r", strings.Repeat("x", 200) + "\r$ ", "\x1b[5;5H", "\x1b[1;5r", "\x1bM", "\x1b7", "\x1b[4h", "\x1b[?7l", "\x1b[L", "\x0e"} {
		var l line
		if l.output([]byte(out)); l.end(1) {
			t.Errorf("%q: %+v", out, l)
		}
	}
}

// Whatever the machine answers and whenever, the screen ends up as without guesses.
func FuzzScreen(f *testing.F) {
	for seed := range uint64(200) {
		f.Add(seed, uint8(200))
	}
	f.Fuzz(func(t *testing.T, seed uint64, n uint8) {
		synctest.Test(t, func(t *testing.T) {
			r, user := rand.New(rand.NewPCG(seed, 1)), rand.New(rand.NewPCG(seed, 2))
			prompt := []string{"$ ", "me@host:~$ ", "", "\x1b[31m>\x1b[0m ", "é> "}[r.IntN(5)]
			bash := []func(string) func(string) string{shell, zsh}[r.IntN(2)](prompt)
			noise := []string{"x", "\r\n", "\b", "\b \b", "\x1b[K", "\r", "\x1b[A", "\x1b[J", "\x1b[H\x1b[2J", "\x1b[2C", "\x1b[3D",
				"\x1b[1m", "\x1b[0m", "\x1b[?1049h", "\x1b[?1049l", "Password: ", strings.Repeat("y", 70), zshBlank, prompt}
			odd := r.IntN(4)
			s := startAt(time.Duration(r.IntN(2))*rtt, func(keys string) string {
				switch out := bash(keys); {
				case r.IntN(20) < odd:
					return noise[r.IntN(len(noise))] + out
				case r.IntN(20) < odd:
					return out + noise[r.IntN(len(noise))]
				case r.IntN(40) < odd:
					return ""
				default:
					return out
				}
			})
			defer s.end()
			s.answer(prompt)
			keys := []string{"a", "b", "c", " ", "\x7f", "\x7f", "\r", "\x1b[A", "\t", "é", "ab", "\x15"}
			for range n {
				time.Sleep([]time.Duration{0, time.Millisecond, 30 * time.Millisecond, rtt / 2, 2 * rtt}[user.IntN(5)])
				s.press(keys[user.IntN(len(keys))])
				if user.IntN(50) < odd {
					s.answer(noise[user.IntN(len(noise))])
				}
			}
			s.settle(t)
		})
	})
}

func TestReceiveEchoZeroAlloc(t *testing.T) {
	term := New(strings.NewReader(""), io.Discard, rtt)
	shownBuf := []key{{c: 'a', before: ' ', at: time.Now()}}
	hiddenBuf := []key{shownBuf[0]}
	bsKey := key{c: backspace, before: 'a', at: time.Now()}
	part := []byte("\b\x1b[")
	input := []byte{'a'}
	allocs := testing.AllocsPerRun(100, func() {
		term.shown = shownBuf
		term.part = term.part[:0]
		if got := term.receive(input); got != nil {
			t.Fatalf("unexpected output: %q", got)
		}
		if whole, begun := bsKey.matchEcho(part); whole || !begun {
			t.Fatalf("matchEcho = (%v, %v), want (false, true)", whole, begun)
		}
		term.hidden = hiddenBuf
		if !term.matchesHiddenPrefix(input) {
			t.Fatal("matchesHiddenPrefix returned false")
		}
	})
	if allocs != 0 {
		t.Fatalf("receive echo allocs = %v, want 0", allocs)
	}
}

func BenchmarkReceiveEcho(b *testing.B) {
	term := New(strings.NewReader(""), io.Discard, rtt)
	shownBuf := []key{{c: backspace, before: 'x', at: time.Now()}}
	seq := []byte(erase)
	b.ReportAllocs()
	for b.Loop() {
		term.shown = shownBuf
		term.part = term.part[:0]
		term.receive(seq)
	}
}

func TestLateUndoResetsOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		quiet := false
		bash := shell("$ ")
		s := startAt(rtt, func(keys string) string {
			if quiet {
				return ""
			}
			return bash(keys)
		})
		defer s.end()
		s.answer("$ ")
		time.Sleep(rtt)
		s.order.Lock()
		quiet = true
		s.order.Unlock()
		if got := s.press("abc"); got != "abc" {
			t.Fatalf("predicted %q, want abc", got)
		}
		// Let the late timer erase the un-echoed guesses.
		time.Sleep(3 * patience)
		synctest.Wait()
		s.mu.Lock()
		ownAfterUndo := s.own
		s.mu.Unlock()
		if ownAfterUndo != 0 {
			t.Fatalf("own after late undo = %d, want 0", ownAfterUndo)
		}
		// Once echoing resumes, backspaces must not predictively erase into the prompt.
		s.order.Lock()
		quiet = false
		s.order.Unlock()
		s.press("d")
		time.Sleep(2 * rtt)
		if got := s.press("\x7f"); got != erase {
			t.Fatalf("first backspace showed %q, want erase", got)
		}
		if got := s.press("\x7f"); got != "" {
			t.Fatalf("second backspace erased into prompt: %q", got)
		}
		s.settle(t)
	})
}

func TestCompoundExtendedColorSGR(t *testing.T) {
	var l line
	// 256-color fg + 256-color bg in one sequence, then only fg reset: bg must remain active.
	l.output([]byte("\x1b[38;5;208;48;5;234mhi\x1b[39m$ "))
	if l.style == 0 || l.end(1) {
		t.Fatalf("background color lost after 38;5;...;48;5;... + 39: style=%#x", l.style)
	}
	l.output([]byte("\x1b[49m"))
	if l.style != 0 || !l.end(1) {
		t.Fatalf("style not cleared after 49: style=%#x", l.style)
	}
	// Truecolor followed by reset in the same sequence must clear style.
	l = line{}
	l.output([]byte("\x1b[38;2;255;128;0;0m$ "))
	if l.style != 0 || !l.end(1) {
		t.Fatalf("style not cleared by trailing ;0 after 38;2: style=%#x", l.style)
	}
	// Truncated extended color must mark unknown rather than clearing style.
	l = line{}
	l.output([]byte("\x1b[38;5m$ "))
	if l.style&unknown == 0 || l.end(1) {
		t.Fatalf("truncated 38;5 did not set unknown: style=%#x", l.style)
	}
}
