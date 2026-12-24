//go:build unix

package libvirt

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
)

func TestGraphicsPassesADescriptor(t *testing.T) {
	fail := true
	s := &Server{Graphics: func(context.Context, UUID) (func(net.Conn), error) {
		if fail {
			return nil, errors.New("no route")
		}
		return func(c net.Conn) { _, _ = io.Copy(c, io.LimitReader(c, 4)) }, nil
	}}
	d := worker(Running)
	d.VNC = 5900
	s.Update([]Domain{d})
	c := serve(t, s)
	args := func(e *encoder) { domainArg(UUID{1})(e); e.u32(0); e.u32(0) }
	if _, code, msg := c.call(procDomainOpenGraphicsFD, args); code == 0 || msg != "no route" {
		t.Fatalf("failed display: %d %q", code, msg)
	}
	fail = false
	var e encoder
	args(&e)
	c.send(header{prog: program, vers: 1, proc: procDomainOpenGraphicsFD, serial: 7}, e.b)
	if h, r := c.next(); h.kind != kindReplyFDs || h.serial != 7 || h.status != statusOK || r.u32() != 1 {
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
	defer display.Close()
	if _, err := display.WriteString("ping"); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(display); string(got) != "ping" || err != nil {
		t.Fatalf("%q, %v", got, err)
	}
}
