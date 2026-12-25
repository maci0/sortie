package vm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestStreamReusesConnectionAndChannel(t *testing.T) {
	srv, s := setup(t)
	v, err := Dial(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	st, err := v.OpenStream(t.Context(), "n=0", "n=$((n+1)); printf '%s:%s\\n' \"$n\" \"$_sortie_req\"")
	if err != nil {
		t.Fatal(err)
	}
	for i, req := range []string{"a", "b", "c"} {
		got, err := st.Call(t.Context(), req)
		want := string(rune('1'+i)) + ":" + req
		if err != nil || got != want {
			t.Fatalf("call %d = %q, %v; want %q", i, got, err, want)
		}
	}
	if conns := srv.Conns(); conns != 1 {
		t.Fatalf("connections = %d, want 1", conns)
	}
	if cmds := len(srv.Commands()); cmds != 1 {
		t.Fatalf("commands = %d, want 1", cmds)
	}
	st.Close()
	if _, err := v.OutputCtx(t.Context(), "true"); err != nil {
		t.Fatalf("VM closed after Stream.Close: %v", err)
	}
}

func TestStreamFormattingAndNonzeroReuse(t *testing.T) {
	_, s := setup(t)
	v, err := Dial(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	body := `case "$_sortie_req" in
empty) ;;
nonl) printf 'no-newline' ;;
multi) printf 'line1\nline2\n' ;;
crlf) printf 'hello\r\n' ;;
fail) printf 'partial'; false ;;
stdin) cat ;;
esac`
	st, err := v.OpenStream(t.Context(), "", body)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	for _, tc := range []struct {
		req  string
		want string
		code int
	}{
		{"empty", "", 0},
		{"nonl", "no-newline", 0},
		{"multi", "line1\nline2", 0},
		{"crlf", "hello", 0},
		{"fail", "partial", 1},
		{"stdin", "", 0},
		{"nonl", "no-newline", 0},
	} {
		got, err := st.Call(t.Context(), tc.req)
		if tc.code == 0 {
			if err != nil || got != tc.want {
				t.Errorf("%s = %q, %v; want %q, nil", tc.req, got, err, tc.want)
			}
			continue
		}
		var ee *StreamExitError
		if !errors.As(err, &ee) || ee.Code != tc.code || got != tc.want {
			t.Errorf("%s = %q, %v; want %q, exit %d", tc.req, got, err, tc.want, tc.code)
		}
	}
	if _, err := st.Call(t.Context(), "bad\nreq"); err == nil {
		t.Error("accepted request with newline")
	}
}

func TestStreamReplyCap(t *testing.T) {
	_, s := setup(t)
	v, err := Dial(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	st, err := v.OpenStream(t.Context(), "", "dd if=/dev/zero bs=1024 count=1025 2>/dev/null | tr '\\0' 'x'")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.Call(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("oversized reply = %v, want limit error", err)
	}
}

func TestStreamCancelAbortsCall(t *testing.T) {
	_, s := setup(t)
	v, err := Dial(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	st, err := v.OpenStream(t.Context(), "", "sleep 60")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = st.Call(ctx, "")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 10*time.Second {
		t.Fatalf("cancelled call = %v after %s", err, time.Since(start))
	}
}
