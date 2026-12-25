package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// ls -o json names the local checkout and, for an SSH transport only, the machine's host:port;
// a tailcat address is a relay credential and never appears.
func TestLsJSONHostAndDir(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	dir := t.TempDir()
	if err := st.Save(&session.Session{ID: "1207-155553", Backend: "ssh", Repo: "o/r", Branch: "main", Dir: dir,
		Transport: session.TransportSSH, Addr: "127.0.0.1:1", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	out, _, code := runJSON(t, st, "-o", "json", "ls")
	var ls struct{ Items []map[string]json.RawMessage }
	if code != 0 || json.Unmarshal([]byte(out), &ls) != nil || len(ls.Items) != 1 {
		t.Fatalf("ls: exit %d, stdout %q", code, out)
	}
	want, _ := json.Marshal(dir)
	if got := ls.Items[0]; string(got["host"]) != `"127.0.0.1:1"` || string(got["dir"]) != string(want) {
		t.Errorf("ls item host %s dir %s, want \"127.0.0.1:1\" and %s", got["host"], got["dir"], want)
	}
	if h := sshHost(&session.Session{Transport: session.TransportTailcat, Addr: "tcpSECRET"}); h != nil {
		t.Errorf("tailcat session host %q, want nil", *h)
	}
}

func TestListWatchSSHReusesConnectionAndChannel(t *testing.T) {
	f := newFixture(t)
	f.s.Profile = "shell"
	f.s.Base, f.s.Workdir, f.s.Repo, f.s.Branch, f.s.Dir = "", "", "", "", ""
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	f.app.Out = &bytes.Buffer{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	passes := 0
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		passes++
		if passes == 2 {
			cancel()
		}
		return ctx.Err()
	}
	beforeConns := f.srv.Conns()
	beforeCmds := len(f.srv.Commands())
	if err := f.app.list(ctx, "ls", "--watch"); !errors.Is(err, context.Canceled) || passes != 2 {
		t.Fatalf("ls --watch = %v after %d passes", err, passes)
	}
	if got := f.srv.Conns() - beforeConns; got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
	if got := len(f.srv.Commands()) - beforeCmds; got != 1 {
		t.Errorf("commands = %d, want 1", got)
	}
}
