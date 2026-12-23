package vm

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
)

// Input typed while the connection was down reaches the session that replaces it.
func TestInputPumpKeepsInputAcrossSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src, keyboard := io.Pipe()
		p := newInputPump(src)
		dropped := make(chan struct{})
		first := make(chan []byte)
		go func() {
			b, _ := io.ReadAll(p.reader(dropped))
			first <- b
		}()
		if _, err := keyboard.Write([]byte("one")); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		close(dropped)
		if got := <-first; string(got) != "one" {
			t.Fatalf("first session read %q", got)
		}
		go func() {
			_, _ = keyboard.Write([]byte("two"))
			_ = keyboard.Close()
		}()
		var second bytes.Buffer
		if _, err := io.Copy(&second, p.reader(make(chan struct{}))); err != nil || second.String() != "two" {
			t.Fatalf("second session read %q, %v", second.String(), err)
		}
	})
}

// typedConsole reads as os.File does on a Windows console: a Ctrl-Z ends the read before it, then reads as io.EOF.
type typedConsole struct{ keys string }

func (c *typedConsole) Read(b []byte) (int, error) {
	if c.keys == "" {
		return 0, os.ErrClosed
	}
	if c.keys[0] == 0x1a {
		c.keys = c.keys[1:]
		return 0, io.EOF
	}
	n := copy(b, c.keys)
	if i := strings.IndexByte(c.keys[:n], 0x1a); i >= 0 {
		n = i
	}
	c.keys = c.keys[n:]
	return n, nil
}

// Ctrl-Z suspends a program on the machine. It must not end the keyboard.
func TestConsoleInputPassesCtrlZ(t *testing.T) {
	const keys = "vi\x1afg\x1a\x1a\r"
	in := newInputPump(consoleInput{&typedConsole{keys}}).reader(make(chan struct{}))
	got, err := io.ReadAll(in)
	if string(got) != keys || !errors.Is(err, os.ErrClosed) {
		t.Errorf("read %q, %v, want %q and the closed console", got, err, keys)
	}
}
