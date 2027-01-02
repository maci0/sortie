package cli

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode"

	"github.com/maci0/sortie/internal/libvirt"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
	"github.com/maci0/sortie/internal/vnc"
)

// waiting tells whether s has something to take.
func (s *spare[T]) waiting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value != nil
}

// A console and a display take what waits for them, and the next ones wait after they end.
func TestLibvirtReady(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sortie libvirt requires Linux or macOS")
	}
	a, s, _ := streamCmdFixture(t)
	a.Sleep = func(ctx context.Context, _ time.Duration) error {
		time.Sleep(time.Millisecond)
		return ctx.Err()
	}
	s.Repo, s.Workdir = "o/later", "~/.sortie/"+s.ID+"/later" // of a Gauntlet that has not cloned its repository yet
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	v, err := vm.Dial(ctx, connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	if _, err := v.OutputCtx(ctx, "echo 'pwd; echo prompt' >~/.bash_profile"); err != nil {
		t.Fatal(err)
	}
	w := newLibvirtWatch(a)
	l := newLink(v)
	w.links[s.ID] = l
	port := vncServer(t, "\x01\x01")
	w.seen[s.ID] = machine{state: libvirt.Running, hardware: libvirt.Hardware{VNC: port}}
	prepared := make(chan struct{})
	pctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() { defer close(prepared); w.prepare(pctx, s, l) }()
	until := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			if ctx.Err() != nil {
				t.Fatal("no " + what)
			}
			time.Sleep(time.Millisecond)
		}
	}

	console := func() string {
		t.Helper()
		var out strings.Builder
		if err := w.console(ctx, sessionUUID(s.ID), strings.NewReader("echo $((6*7))\nexit\n"), &out); err != nil || !strings.Contains(out.String(), "42") {
			t.Fatalf("console: %q, %v", &out, err)
		}
		return out.String()
	}
	console()
	if l.ready.shell.waiting() {
		t.Error("a shell waits outside of the repository")
	}
	if _, err := v.OutputCtx(ctx, "mkdir -p "+s.Workdir); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		until("shell", l.ready.shell.waiting)
		if out := console(); !strings.Contains(out, "/later\nprompt\n") {
			t.Errorf("%q", out)
		}
	}
	until("shell", l.ready.shell.waiting)
	first := l.ready.shell.value
	w.mu.Lock()
	l.heard = a.now().Add(-libvirtFresh)
	w.mu.Unlock()
	console()
	if l.ready.shell.value != first {
		t.Error("used the shell of a connection that can be lost")
	}
	w.mu.Lock()
	l.heard = a.now()
	w.mu.Unlock()

	if l.ready.picture.waiting() {
		t.Error("fetched the picture of a server that can end with its first viewer")
	}
	w.mu.Lock()
	m := w.seen[s.ID]
	m.xvnc = port
	w.seen[s.ID] = m
	w.mu.Unlock()
	open := func() (viewer net.Conn, served chan struct{}) {
		t.Helper()
		return openDisplayOf(ctx, t, w, s)
	}
	for range 2 {
		until("picture", l.ready.picture.waiting)
		viewer, served := open()
		if l.ready.picture.waiting() {
			t.Error("did not use the picture")
		}
		viewer.Close()
		<-served
	}
	until("picture", l.ready.picture.waiting)
	until("end of the last fetch", func() bool { return len(w.loading) == 0 })

	// A display that was used is ready again without another connection. A click does not wait for the pictures of
	// other machines.
	for range cap(w.loading) {
		w.loading <- struct{}{}
	}
	attempting := func() bool {
		l.ready.picture.mu.Lock()
		defer l.ready.picture.mu.Unlock()
		return l.ready.picture.opening != nil
	}
	for range 2 {
		viewer, served := open()
		viewer.Close()
		<-served
		until("display of the last window", l.ready.picture.waiting)
	}
	viewer, served := open()
	for i := range uint32(300) { // more than Sortie can release for the next viewer
		_, _ = viewer.Write(be([]byte{4, 1, 0, 0}, i))
	}
	viewer.Close()
	<-served
	until("attempt to get another picture", attempting)
	if l.ready.picture.waiting() {
		t.Error("the picture did not wait for those of other machines")
	}
	viewer, served = open()
	if attempting() {
		t.Error("opened a second connection instead of waiting for the first")
	}
	viewer.Close()
	<-served
	until("display of the last window", l.ready.picture.waiting)
	for range cap(w.loading) {
		<-w.loading
	}
	stop()
	<-prepared
	if l.ready.shell.waiting() || l.ready.picture.waiting() {
		t.Error("something waits after the end")
	}
	if _, err := v.OutputCtx(ctx, "true"); err != nil {
		t.Errorf("the end closed the connection: %v", err)
	}
}

// openDisplayOf returns a viewer of a machine that shows its display.
func openDisplayOf(ctx context.Context, t *testing.T, w *libvirtWatch, s *session.Session) (viewer net.Conn, served chan struct{}) {
	t.Helper()
	viewer, server := net.Pipe()
	served = make(chan struct{})
	go func() { defer close(served); w.graphics(ctx, sessionUUID(s.ID), server) }()
	go func() {
		_, _ = viewer.Write(be("RFB 003.008\n\x01\x01", []byte{3, 0}, uint16(0), uint16(0), uint16(9), uint16(9)))
	}()
	got := make([]byte, 12+2+4+24+4+len(vncShown))
	if _, err := io.ReadFull(viewer, got); err != nil || !strings.HasSuffix(string(got), "desk"+vncShown) {
		t.Fatalf("%q, %v", got, err)
	}
	return viewer, served
}

// A display whose picture was not ready is after its first window.
func TestLibvirtKeepsUnpreparedDisplay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sortie libvirt requires Linux or macOS")
	}
	a, s, _ := streamCmdFixture(t)
	resting := make(chan struct{}, 9)
	a.Sleep = func(ctx context.Context, _ time.Duration) error { // forever
		resting <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	v, err := vm.Dial(ctx, connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	w := newLibvirtWatch(a)
	l := newLink(v)
	w.links[s.ID] = l
	port := vncServer(t, "\x01\x01")
	w.seen[s.ID] = machine{state: libvirt.Running, hardware: libvirt.Hardware{VNC: port}}
	prepared := make(chan struct{})
	pctx, stop := context.WithCancel(ctx)
	go func() {
		defer close(prepared)
		l.ready.picture.keep(pctx, a.sleep, func() (*vnc.Server, time.Duration) { return nil, time.Hour }, (*vnc.Server).Ended)
	}()
	<-resting
	viewer, served := openDisplayOf(ctx, t, w, s)
	viewer.Close()
	<-served
	if l.ready.picture.waiting() || len(resting) > 0 {
		t.Error("kept a server that can end with its first viewer")
	}
	w.mu.Lock()
	m := w.seen[s.ID]
	m.xvnc = port
	w.seen[s.ID] = m
	w.mu.Unlock()
	viewer, served = openDisplayOf(ctx, t, w, s)
	viewer.Close()
	<-served
	for !l.ready.picture.waiting() {
		if ctx.Err() != nil {
			t.Fatal("did not keep the display")
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	<-prepared
}

func TestSpareOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		ended := map[*int]bool{}
		s := newSpare(func(v *int) { ended[v] = true })
		early := new(int)
		s.offer(early)
		if !ended[early] {
			t.Error("kept what nobody waits for")
		}
		attempts := 0
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.keep(ctx, (&App{}).sleep, func() (*int, time.Duration) { attempts++; return nil, time.Hour }, func(*int) <-chan struct{} { return nil })
		}()
		synctest.Wait()
		first, second := new(int), new(int)
		s.offer(first)
		s.offer(second)
		synctest.Wait()
		if !ended[second] || ended[first] {
			t.Error("did not keep the first of two")
		}
		v, free := s.take()
		if v != first || attempts != 1 {
			t.Fatalf("%v is ready after %d attempts", v, attempts)
		}
		free(nil)
		time.Sleep(time.Hour)
		synctest.Wait()
		if s.waiting() || attempts != 3 {
			t.Errorf("%d attempts", attempts)
		}
		third := new(int)
		s.offer(third)
		cancel()
		<-done
		if !ended[third] {
			t.Error("the last one did not end")
		}
	})
}

func TestSpareIsReplacedWhenItEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type item struct{ ended chan struct{} }
		ctx, cancel := context.WithCancel(t.Context())
		opened, stopped := 0, 0
		s := newSpare(func(*item) { stopped++ })
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.keep(ctx, (&App{}).sleep, func() (*item, time.Duration) {
				if opened++; opened == 1 {
					return nil, time.Second
				}
				return &item{make(chan struct{})}, 0
			}, func(i *item) <-chan struct{} { return i.ended })
		}()
		if v, _ := s.take(); v != nil {
			t.Fatal("took what is not there")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		close(s.value.ended) // unused
		synctest.Wait()
		if s.waiting() {
			t.Fatal("offers what has ended")
		}
		time.Sleep(libvirtRetry)
		synctest.Wait()
		v, free := s.take()
		if v == nil || opened != 3 {
			t.Fatalf("%v after %d attempts", v, opened)
		}
		close(v.ended) // in use
		time.Sleep(time.Hour)
		if s.waiting() || opened != 3 {
			t.Fatal("replaced before the user was done")
		}
		free(nil)
		synctest.Wait()
		if !s.waiting() || opened != 4 {
			t.Fatalf("not replaced after %d attempts", opened)
		}
		v, free = s.take()
		free(v)
		synctest.Wait()
		if again, _ := s.take(); again != v || opened != 4 {
			t.Fatal("does not offer again what can be used again")
		}
		free(v)
		synctest.Wait()
		cancel()
		<-done
		if s.waiting() || stopped != 1 {
			t.Fatalf("stopped %d", stopped)
		}
	})
}

func TestSpareInUseAtTheEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		stopped := 0
		s := newSpare(func(*int) { stopped++ })
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.keep(ctx, (&App{}).sleep, func() (*int, time.Duration) { return new(int), 0 }, func(*int) <-chan struct{} { return nil })
		}()
		synctest.Wait()
		v, free := s.take()
		cancel()
		<-done
		if stopped != 0 {
			t.Fatal("stopped what is in use")
		}
		if free(v); stopped != 1 {
			t.Fatal("did not stop it after its use")
		}
	})
}

func TestReadings(t *testing.T) {
	var got []string
	r := &readings{each: func(raw string) error {
		if raw == "bad" {
			return errReading
		}
		got = append(got, raw)
		return nil
	}}
	for part := range strings.SplitSeq("a\nb|\n.|\nc\n.\nd\n.\n.e|\n.\n", "|") {
		if n, err := r.Write([]byte(part)); n != len(part) || err != nil {
			t.Fatalf("%d, %v", n, err)
		}
	}
	if want := []string{"a\nb", "c", "d", ".e"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if _, err := r.Write([]byte("bad\n.\n")); !errors.Is(err, errReading) {
		t.Errorf("%v", err)
	}
	r = &readings{}
	if _, err := r.Write(make([]byte, maxHeld)); err != nil {
		t.Error(err)
	}
	if _, err := r.Write([]byte{0}); !errors.Is(err, errReading) {
		t.Errorf("without an end: %v", err)
	}
}

// A machine that answers without counters is running. It is asked again on the same connection.
func TestLibvirtWithoutCounters(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc of the test machine")
	}
	a, s, _ := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	w := newLibvirtWatch(a)
	l := newLink(v)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	readings := 0
	if w.stream(ctx, s, l, func() {
		if readings++; readings == 2 { // the second one has only counters
			cancel()
		}
	}) {
		t.Error("the end of the reader is one of the command")
	}
	m := w.seen[s.ID]
	if m.kernel == "" || m.raw == "" || strings.Contains(m.raw, "\n.") || m.sample.At.IsZero() || l.heard.IsZero() {
		t.Errorf("%+v", m)
	}
	v.Close()
	if w.stream(t.Context(), s, l, func() {}) {
		t.Error("the end of the connection is one of the command")
	}
}

// A reader follows its session: a new address is tried at once, and a removed session has no reader.
func TestLibvirtFollowsTheStore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sortie libvirt requires Linux or macOS")
	}
	a, s, _ := streamCmdFixture(t)
	addr := s.Addr
	s.Addr = "127.0.0.1:1"
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	// Ensure the address update changes directory mtime even on coarse clocks.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(a.Store.Dir, old, old); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	a.Now = func() time.Time { return start } // so that the list is never due without a change
	a.Sleep = func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	w := newLibvirtWatch(a)
	done := make(chan struct{})
	go func() { defer close(done); w.run(ctx, []*session.Session{s}) }()
	defer func() { cancel(); <-done }()
	until := func(what string, ok func() bool) {
		t.Helper()
		for {
			w.mu.Lock()
			is := ok()
			w.mu.Unlock()
			if is {
				return
			}
			if ctx.Err() != nil {
				t.Fatal("no " + what)
			}
			time.Sleep(time.Millisecond)
		}
	}
	until("answer to the first attempt", func() bool { return w.seen[s.ID].state != 0 })
	moved := *s
	moved.Addr = addr
	if err := a.Store.Save(&moved); err != nil {
		t.Fatal(err)
	}
	until("connection to the new address", func() bool { return w.links[s.ID] != nil })
	if err := a.Store.Remove(s.ID); err != nil {
		t.Fatal(err)
	}
	until("end of the connection", func() bool { return w.links[s.ID] == nil && len(w.opening) == 0 })
}

func TestLibvirtRetries(t *testing.T) {
	var waits []time.Duration
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	a.Sleep = func(_ context.Context, d time.Duration) error {
		if waits = append(waits, d/time.Second); len(waits) == 7 {
			return context.Canceled
		}
		return nil
	}
	newLibvirtWatch(a).read(t.Context(), "1207-150000")
	if want := []time.Duration{1, 2, 4, 8, 16, 30, 30}; !slices.Equal(waits, want) {
		t.Errorf("waits %d, want %d seconds", waits, want)
	}
}

// However the output of a machine arrives, it gives the same bounded facts.
func FuzzReadings(f *testing.F) {
	f.Add([]byte(testReading+"\n.\nx86_64\n100\n4\n501\n8000 6000\n10 20\n.\n"), uint8(7))
	f.Add([]byte("x86_64\n100\n4\n1\n9 9\n1 2\nio 1 2\nall\nvnc 170D\nxvnc 5901\nnic e 52:54:00:00:00:01\ninet 10.0.0.1/8\nsystem \x1b\t[2J\xff\n.\n"), uint8(1))
	control := func(r rune) bool { return unicode.IsControl(r) && r != '\t' } // the XML encoder escapes a tab
	f.Fuzz(func(t *testing.T, in []byte, cut uint8) {
		read := func(step int) (m machine, n int, err error) {
			r := &readings{each: func(raw string) (err error) {
				n++
				m, err = parseMachine(m, raw, time.Unix(int64(n), 0))
				return err
			}}
			for part := range slices.Chunk(in, step) {
				if _, err = r.Write(part); err != nil {
					break
				}
			}
			return m, n, err
		}
		a, n, errA := read(max(1, len(in)))
		b, k, errB := read(int(cut) + 1)
		if a != b || n != k || errors.Is(errA, errReading) != errors.Is(errB, errReading) {
			t.Fatalf("%+v, %d, %v in one piece, %+v, %d, %v in more", a, n, errA, b, k, errB)
		}
		for _, text := range []string{a.system, a.kernel, a.hardware.CPUModel, a.hardware.DiskDevice, a.hardware.DiskFormat, a.hardware.NIC} {
			if len([]rune(text)) > 200 || strings.ContainsFunc(text, control) {
				t.Errorf("%q", text)
			}
		}
	})
}
