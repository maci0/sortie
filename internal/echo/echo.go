// Package echo shows what is typed into a distant terminal at once instead of after a round trip, as mosh
// does. It shows a key only if its echo is certain: at the end of a line, at the first prompt of a shell, or after
// the machine echoed the key before unchanged or printed a prompt like one at which it did so earlier. So a
// password does not appear, and full-screen programs and shells that color their input get no guesses. When the
// machine sends anything but the expected echo, the guesses are erased first, so the screen always ends up as the
// machine wants it.
package echo

import (
	"bytes"
	"io"
	"regexp"
	"slices"
	"sync"
	"time"
)

const (
	near       = 20 * time.Millisecond // an echo as fast as this needs no guess
	patience   = time.Second           // at least, for the echo of a guess
	maxPending = 256                   // keys without an echo
	maxWrong   = 5                     // guesses in a row, after which Terminal makes no more
	maxPrompts = 16
	backspace  = 0x7f
	erase      = "\b\x1b[K"
)

// key is one that the machine has not echoed.
type key struct {
	c      byte // printable, or backspace
	before byte // the character left of the cursor
	at     time.Time
	prompt string // the line before the first key on it
}

// matchEcho reports whether part matches or begins any sequence the machine can answer to k.
func (k key) matchEcho(part []byte) (whole, begun bool) {
	check := func(want []byte) {
		if len(part) == len(want) && bytes.Equal(part, want) {
			whole, begun = true, true
		} else if len(part) < len(want) && bytes.HasPrefix(want, part) {
			begun = true
		}
	}
	if k.c == backspace {
		eraseSeq := [4]byte{'\b', 0x1b, '[', 'K'}
		bsSeq := [3]byte{'\b', ' ', '\b'}
		check(eraseSeq[:])
		check(bsSeq[:])
		return whole, begun
	}
	single := [1]byte{k.c}
	redraw := [3]byte{'\b', k.before, k.c} // zsh writes the first character of a word again
	check(single[:])
	check(redraw[:])
	return whole, begun
}

// Terminal sits between the keyboard and the screen of a console on one side and the machine on the other.
type Terminal struct {
	keys   io.Reader
	screen io.Writer

	mu      sync.Mutex // also orders the writes to screen
	line    line       // as on the screen
	shown   []key      // on the screen before their echo
	hidden  []key      // typed after those
	part    []byte     // of the echo of shown[0], received
	own     int        // characters before the cursor that were typed, which a backspace erases
	sure    bool       // the next key will be echoed
	begun   bool       // a key was typed
	prompts []string   // at which keys were echoed
	delay   time.Duration
	wrong   int
	timer   *time.Timer
}

// New returns a Terminal whose Read gives the keys to send to the machine and whose Write takes its output. rtt is
// the round trip to the machine, or 0 if it is not known.
func New(keys io.Reader, screen io.Writer, rtt time.Duration) *Terminal {
	return &Terminal{keys: keys, screen: screen, delay: rtt}
}

func (t *Terminal) Read(p []byte) (int, error) {
	n, err := t.keys.Read(p)
	t.mu.Lock()
	defer t.mu.Unlock()
	if serr := t.press(p[:n]); err == nil {
		err = serr
	}
	return n, err
}

// press shows the keys whose echo is certain.
func (t *Terminal) press(keys []byte) error {
	var show []byte
	now := time.Now()
	t.begun = t.begun || len(keys) > 0
	for _, c := range keys {
		full := len(t.shown)+len(t.hidden) >= maxPending
		switch guess := t.sure && t.line.end(1) && !full; {
		case c == backspace && guess && t.own > 0:
			t.shown = append(t.shown, key{c: c, before: t.line.before(), at: now})
			t.own--
			t.line.output([]byte(erase))
			show = append(show, erase...)
		case c >= ' ' && c <= '~' && guess:
			t.shown = append(t.shown, key{c, t.line.before(), now, t.prompt()})
			t.own++
			t.line.output([]byte{c})
			show = append(show, c)
		case c >= ' ' && c <= '~' && !full:
			t.sure = false
			t.hidden = append(t.hidden, key{c: c, at: now})
		default: // what follows depends on how the machine takes this one
			t.sure, t.hidden = false, nil
			if c == '\x1b' { // the rest belongs to it
				return t.print(show)
			}
		}
	}
	return t.print(show)
}

func (t *Terminal) print(show []byte) error {
	t.wait()
	if len(show) == 0 {
		return nil
	}
	_, err := t.screen.Write(show)
	return err
}

func (t *Terminal) limit() time.Duration { return max(patience, 4*t.delay) }

func (t *Terminal) wait() {
	if len(t.shown) > 0 && t.timer == nil {
		t.timer = time.AfterFunc(t.limit(), t.late)
	}
}

// late erases guesses whose echo does not come.
func (t *Terminal) late() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.timer = nil
	if len(t.shown) == 0 {
		return
	}
	if rest := t.limit() - time.Since(t.shown[0].at); rest > 0 {
		t.timer = time.AfterFunc(rest, t.late)
		return
	}
	_, _ = t.screen.Write(t.undo()) // a failure ends the console elsewhere
}

// undo returns what erases the guesses, and what the machine sent of the next echo.
func (t *Terminal) undo() []byte {
	var b []byte
	for _, k := range slices.Backward(t.shown) {
		if k.c == backspace {
			b = append(b, k.before)
		} else {
			b = append(b, erase...)
		}
	}
	t.line.output(b)
	rest := t.part
	t.shown, t.hidden, t.part = nil, nil, nil
	t.own, t.sure = 0, false
	t.wrong++
	return append(b, t.pass(rest)...)
}

// pass returns output of the machine that is no echo.
func (t *Terminal) pass(p []byte) []byte {
	if len(p) == 0 {
		return nil
	}
	t.line.output(p)
	t.own, t.sure = 0, false
	if !t.atPrompt() {
		t.hidden = nil
	} else if len(t.hidden) == 0 { // others are echoed next
		t.sure = t.useful()
	}
	return p
}

// useful tells whether a guess gains time and is likely right.
func (t *Terminal) useful() bool { return t.wrong < maxWrong && t.delay >= near }

func (t *Terminal) atPrompt() bool {
	if !t.line.end(1) {
		return false
	}
	if !t.begun && firstPrompt.Match(t.line.text) {
		return true
	}
	text := t.line.text
	return slices.ContainsFunc(t.prompts, func(p string) bool {
		return len(text) == len(p) && string(text) == p || // same prompt
			len(p) > 2 && len(text) >= len(p) && string(text[:len(p)]) == p || // with a completed or recalled command
			len(p) > 6 && len(text) > 6 && string(text[:4]) == p[:4] && string(text[len(text)-2:]) == p[len(p)-2:] // in another directory
	})
}

// firstPrompt is for the usual shells and for themes, which have symbols in the line. A login script that asks for a
// password first ends its question otherwise.
var firstPrompt = regexp.MustCompile(`[$#%>] ?$|\x00(.*[^:?])? $`)

func (t *Terminal) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := t.screen.Write(t.receive(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// receive returns what output of the machine changes on the screen.
func (t *Terminal) receive(p []byte) []byte {
	for len(t.shown) > 0 && len(p) > 0 {
		t.part = append(t.part, p[0])
		p = p[1:]
		whole, begun := t.shown[0].matchEcho(t.part)
		switch {
		case whole:
			t.delay, t.wrong = time.Since(t.shown[0].at), 0
			t.learn(t.shown[0].prompt)
			t.shown, t.part = t.shown[1:], t.part[:0]
		case !begun:
			return append(t.undo(), t.pass(p)...)
		}
	}
	if len(p) == 0 {
		return nil
	}
	echoed := p
	if before := t.line.before(); before != 0 && len(p) > 2 && p[0] == '\b' && p[1] == before {
		echoed = p[2:]
	}
	if !t.matchesHiddenPrefix(echoed) {
		return t.pass(p)
	}
	// A key that was not shown is echoed, and nothing else came.
	t.learn(t.prompt())
	t.line.output(p)
	t.own += len(echoed)
	t.delay = time.Since(t.hidden[0].at)
	rest := t.hidden[len(echoed):]
	t.hidden = nil
	t.sure = t.useful()
	out := slices.Clone(p)
	for i, k := range rest { // typed meanwhile
		if !t.sure || !t.line.end(1) {
			t.hidden, t.sure = rest[i:], false
			break
		}
		k.before = t.line.before()
		t.shown = append(t.shown, k)
		t.own++
		var one = [1]byte{k.c}
		t.line.output(one[:])
		out = append(out, k.c)
	}
	t.wait()
	return out
}

// prompt returns the line up to the cursor unless keys are on it.
func (t *Terminal) prompt() string {
	if t.own > 0 || !t.line.end(1) {
		return ""
	}
	return string(t.line.text)
}

// learn notes that keys are echoed at a prompt.
func (t *Terminal) learn(prompt string) {
	if prompt != "" && !slices.Contains(t.prompts, prompt) {
		t.prompts = append(t.prompts[max(0, len(t.prompts)-maxPrompts+1):], prompt)
	}
}

func (t *Terminal) matchesHiddenPrefix(echoed []byte) bool {
	if len(echoed) > len(t.hidden) {
		return false
	}
	for i, c := range echoed {
		if t.hidden[i].c != c {
			return false
		}
	}
	return true
}
