package vm

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// Like ssh: a command that exits 0 without reading all its input succeeded.
func TestRunCtxUnreadInput(t *testing.T) {
	_, s := setup(t)
	v := dialTest(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := v.RunCtx(ctx, "head -c 1 >/dev/null", endless{}, nil, nil); err != nil {
		t.Errorf("exit 0 with unread input = %v", err)
	}
	var exit *ssh.ExitError
	if err := v.RunCtx(ctx, "exit 3", endless{}, nil, nil); !errors.As(err, &exit) || exit.ExitStatus() != 3 {
		t.Errorf("exit 3 with unread input = %v", err)
	}
	full := errors.New("disk full")
	err := v.RunCtx(ctx, "echo x", endless{}, writerFunc(func([]byte) (int, error) { return 0, full }), nil)
	if !errors.Is(err, full) {
		t.Errorf("failed write with unread input = %v", err)
	}
}
