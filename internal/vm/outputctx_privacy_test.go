package vm

import (
	"context"
	"os"
	"strings"
	"testing"
)

// Remote stderr reaches shareable errors (doctor output, bug reports), so
// the command text (built by callers from workdir/args) never appears in the
// error, and a local-$HOME spelling in the stderr snippet collapses to ~/…
// (the ssh-backend case where both machines share the /home/<user>
// spelling; gitrepo.GitCtx does the same locally).
func TestOutputCtxRedactsHomeAndDropsCommand(t *testing.T) {
	_, s := setup(t)
	v, err := Dial(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	home := os.Getenv("HOME")
	_, err = v.OutputCtx(context.Background(), "echo leaked "+home+"/secret >&2; exit 3")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), home) {
		t.Errorf("OutputCtx error leaks home %q: %v", home, err)
	}
	if !strings.Contains(err.Error(), "leaked") {
		t.Errorf("OutputCtx error dropped stderr diagnostic: %v", err)
	}
	_, err = v.OutputCtx(context.Background(), ": cmdonlymarker123; echo oops >&2; exit 3")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "cmdonlymarker123") {
		t.Errorf("OutputCtx error leaks command text: %v", err)
	}
	if !strings.Contains(err.Error(), "oops") {
		t.Errorf("want stderr in error: %v", err)
	}
}
