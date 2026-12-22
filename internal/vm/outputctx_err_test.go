package vm

import (
	"context"
	"strings"
	"testing"
)

// An OutputCtx error must not echo the command text: callers embed remote
// workdirs and home paths in it, and the error reaches shareable output
// (status, doctor) that redacts home paths everywhere else.
func TestOutputCtxErrorOmitsCommand(t *testing.T) {
	_, s := setup(t)
	v, err := Dial(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	const marker = "SECRET-CMD-MARKER-9f3"
	_, err = v.OutputCtx(context.Background(), "echo "+marker+" >&2; exit 3")
	if err == nil {
		t.Fatal("want error from failing command")
	}
	if strings.HasPrefix(err.Error(), "echo ") || strings.Contains(err.Error(), "; exit 3") {
		t.Errorf("error echoes command text: %v", err)
	}
	if !strings.Contains(err.Error(), marker) {
		t.Errorf("error lost the stderr snippet: %v", err)
	}
}
