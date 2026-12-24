//go:build unix

package libvirt

import (
	"context"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
)

// openDisplay returns what the client gets for a display.
func openDisplay(t *testing.T, c *testClient) *os.File {
	t.Helper()
	c.serial++
	var e encoder
	domainArg(UUID{1})(&e)
	e.u32(0)
	e.u32(0)
	c.send(header{prog: program, vers: 1, proc: procDomainOpenGraphicsFD, serial: c.serial}, e.b)
	if h, r := c.next(); h.kind != kindReplyFDs || h.serial != c.serial || h.status != statusOK || r.u32() != 1 {
		t.Fatalf("reply %+v", h)
	}
	b, oob := make([]byte, 1), make([]byte, 64)
	n, oobn, _, _, err := c.conn.(*net.UnixConn).ReadMsgUnix(b, oob)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	msgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(msgs) != 1 {
		t.Fatal(msgs, err)
	}
	fds, err := syscall.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		t.Fatal(fds, err)
	}
	display := os.NewFile(uintptr(fds[0]), "display")
	t.Cleanup(func() { display.Close() })
	return display
}

func TestGraphicsPassesADescriptor(t *testing.T) {
	connected := make(chan bool)
	s := &Server{Graphics: func(_ context.Context, _ UUID, viewer net.Conn) {
		if <-connected {
			_, _ = io.Copy(viewer, io.LimitReader(viewer, 4))
		}
	}}
	d := worker(Running)
	d.VNC = 5900
	s.Update([]Domain{d})
	c := serve(t, s)
	display := openDisplay(t, c) // before there is a connection to the machine
	if _, err := display.WriteString("ping"); err != nil {
		t.Fatal(err)
	}
	connected <- true
	if got, err := io.ReadAll(display); string(got) != "ping" || err != nil {
		t.Fatalf("%q, %v", got, err)
	}
	display = openDisplay(t, c)
	connected <- false
	if got, err := io.ReadAll(display); len(got) != 0 || err != nil {
		t.Fatalf("failed display: %q, %v", got, err)
	}
}
