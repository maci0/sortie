package vm

import (
	"io"
	"os"
	"runtime"
	"sync"
)

// inputPump reads one source for every attach in turn. An SSH session's own copy loop stays
// blocked in Read after the connection drops and would swallow the first input typed after a
// reconnect.
type inputPump struct {
	chunks chan []byte
	err    error // set before chunks closes

	mu   sync.Mutex // held by the reading session
	rest []byte
}

var terminalInput = sync.OnceValue(func() *inputPump {
	if runtime.GOOS == "windows" {
		return newInputPump(consoleInput{os.Stdin})
	}
	return newInputPump(os.Stdin)
})

// consoleInput reads a Windows console, where os.File reports a typed Ctrl-Z as io.EOF and drops it. A closed
// console gives another error.
type consoleInput struct{ r io.Reader }

func (c consoleInput) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	if n == 0 && err == io.EOF && len(b) > 0 {
		b[0] = 0x1a
		return 1, nil
	}
	return n, err
}

func newInputPump(r io.Reader) *inputPump {
	p := &inputPump{chunks: make(chan []byte)}
	go func() {
		defer close(p.chunks)
		for {
			b := make([]byte, 32<<10)
			n, err := r.Read(b)
			if n > 0 {
				p.chunks <- b[:n]
			}
			if err != nil {
				p.err = err
				return
			}
		}
	}()
	return p
}

// reader reads the source until ended closes. Input it has not returned stays for the next reader.
func (p *inputPump) reader(ended <-chan struct{}) io.Reader { return inputReader{p, ended} }

type inputReader struct {
	p     *inputPump
	ended <-chan struct{}
}

func (r inputReader) Read(b []byte) (int, error) {
	r.p.mu.Lock()
	defer r.p.mu.Unlock()
	if len(r.p.rest) == 0 {
		select {
		case <-r.ended:
			return 0, io.EOF
		case chunk, ok := <-r.p.chunks:
			if !ok {
				return 0, r.p.err
			}
			r.p.rest = chunk
		}
	}
	select {
	case <-r.ended:
		return 0, io.EOF
	default:
	}
	n := copy(b, r.p.rest)
	r.p.rest = r.p.rest[n:]
	return n, nil
}
