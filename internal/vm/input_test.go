package vm

import (
	"bytes"
	"io"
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
