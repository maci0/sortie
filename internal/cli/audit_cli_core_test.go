package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

func TestAuditSortieMuxDispatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SORTIE_MUX is Unix-only")
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("SORTIE_MUX", "relative/mux.sock")

	// Under -o json, invalid SORTIE_MUX produces a JSON usage error envelope.
	var out, errBuf bytes.Buffer
	a := &App{Version: "test", Out: &out, Err: &errBuf, Store: session.DefaultStore(), storeFromEnv: true}
	code := a.exit(t.Context(), a.dispatch(t.Context(), []string{"-o", "json", "ls"}), nil)
	var env struct {
		Error struct {
			Kind    string `json:"kind"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if code != 2 || out.Len() != 0 || json.Unmarshal(errBuf.Bytes(), &env) != nil || env.Error.Kind != kindUsage {
		t.Fatalf("-o json ls with relative SORTIE_MUX: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// doctor runs and reports FAIL for SORTIE_MUX instead of aborting before dispatch.
	out.Reset()
	errBuf.Reset()
	a = &App{Version: "test", Out: &out, Err: &errBuf, Store: session.DefaultStore(), storeFromEnv: true}
	_ = a.dispatch(t.Context(), []string{"doctor", "--backend=ssh", "--host=127.0.0.1:1", "--profile=shell"})
	if !strings.Contains(out.String(), "FAIL  SSH mux socket (SORTIE_MUX)") {
		t.Fatalf("doctor did not run SORTIE_MUX check: out=%q err=%q", out.String(), errBuf.String())
	}

	// Help, version, schema, and per-command help succeed despite relative SORTIE_MUX.
	for _, args := range [][]string{{"--help"}, {"version"}, {"schema", "ls"}, {"run", "--help"}, {"ls", "--help"}} {
		out.Reset()
		errBuf.Reset()
		a = &App{Version: "test", Out: &out, Err: &errBuf, Store: session.DefaultStore(), storeFromEnv: true}
		if err := a.dispatch(t.Context(), args); err != nil {
			t.Errorf("%v with relative SORTIE_MUX failed: %v", args, err)
		}
	}

	// help batch exec works even when XDG_STATE_HOME and SORTIE_MUX are relative.
	t.Setenv("XDG_STATE_HOME", "relative/state")
	out.Reset()
	errBuf.Reset()
	a = &App{Version: "test", Out: &out, Err: &errBuf, Store: session.DefaultStore(), storeFromEnv: true}
	if err := a.dispatch(t.Context(), []string{"help", "batch", "exec"}); err != nil || !strings.Contains(out.String(), "Usage: sortie batch") {
		t.Fatalf("help batch exec with relative state dir: out=%q err=%v", out.String(), err)
	}
}

func TestAuditParseMixedDoubleDashValue(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}

	// "--" as the value of --format must not terminate option parsing before --help.
	var out, errBuf bytes.Buffer
	a := &App{Version: "test", Out: &out, Err: &errBuf, Store: st}
	if err := a.dispatch(t.Context(), []string{"inspect", "--format", "--", "myid", "--help"}); err != nil {
		t.Fatalf("inspect --format -- myid --help: %v", err)
	}
	if !strings.Contains(out.String(), "Usage: sortie inspect") {
		t.Fatalf("expected inspect help, got %q", out.String())
	}

	// A real "--" after "--format --" still terminates option parsing.
	out.Reset()
	errBuf.Reset()
	if err := a.dispatch(t.Context(), []string{"inspect", "--format", "--", "--", "myid", "--help"}); !errors.As(err, new(usageError)) || out.Len() != 0 {
		t.Fatalf("inspect --format -- -- myid --help: out=%q err=%v, want usageError", out.String(), err)
	}

	// ls --format -- --all=false parses --all=false instead of treating it as a positional argument.
	out.Reset()
	errBuf.Reset()
	if err := a.dispatch(t.Context(), []string{"ls", "--format", "--", "--all=false"}); err != nil {
		t.Fatalf("ls --format -- --all=false: %v", err)
	}
}

func TestAuditMisplacedOutputNoEcho(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}

	// Unknown command with -o json must not echo the unknown token.
	_, errOut, code := runJSON(t, st, "secretcmdtoken", "-o", "json")
	if code != 2 || strings.Contains(errOut, "secretcmdtoken") || !strings.Contains(errOut, "unknown command") {
		t.Fatalf("unknown cmd with -o: code=%d err=%q", code, errOut)
	}

	// Misplaced -o=VAL / --output=VAL must not echo arbitrary values after "=".
	for _, args := range [][]string{{"ls", "--output=topsecretval"}, {"ls", "-o=topsecretval"}} {
		_, errOut, code := runJSON(t, st, args...)
		if code != 2 || strings.Contains(errOut, "topsecretval") || !strings.Contains(errOut, "is a global flag") {
			t.Fatalf("%v: code=%d err=%q", args, code, errOut)
		}
	}
}

func TestAuditEmptyBundleV2AndV3(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"v2_standard", "# v2 git bundle\n\n", true},
		{"v2_no_blank", "# v2 git bundle\n", true},
		{"v3_sha256", "# v3 git bundle\n@object-format=sha256\n\n", true},
		{"v3_multi_cap", "# v3 git bundle\n@object-format=sha256\n@filter=blob:none\n\n", true},
		{"v2_with_ref", "# v2 git bundle\n0123456789abcdef0123456789abcdef01234567 refs/heads/main\n\n", false},
		{"v3_with_ref", "# v3 git bundle\n@object-format=sha256\n0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef refs/heads/main\n\n", false},
		{"empty_file", "", false},
		{"garbage", "not a bundle\n", false},
		{"oversized", "# v3 git bundle\n@" + strings.Repeat("a", 300) + "\n\n", false},
	}
	for _, tc := range cases {
		p := filepath.Join(dir, tc.name+".bundle")
		if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := isEmptyBundleFile(p); got != tc.want {
			t.Errorf("isEmptyBundleFile(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

type failWriter struct{ err error }

func (f failWriter) Write([]byte) (int, error) { return 0, f.err }

func TestAuditListFormatWriteErrorAndPartialOutput(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	if err := st.SaveNew(&session.Session{
		ID: "20260101-120000", Backend: "ssh", Transport: session.TransportSSH,
		Addr: "127.0.0.1:22", Profile: "bench", Created: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	// Stdout write failure in ls --format must exit 1 (kindIO), not exit 2 (usageError).
	werr := errors.New("disk full")
	outW := textbound.NewOnceWriter(failWriter{werr})
	var errBuf bytes.Buffer
	a := &App{Version: "test", Out: outW, Err: &errBuf, Store: st}
	err := a.dispatch(t.Context(), []string{"ls", "--format", "{{.ID}}"})
	code := a.exit(t.Context(), err, outW.Err())
	if code != 1 || errors.As(err, new(usageError)) {
		t.Fatalf("ls --format write failure: code=%d err=%v stderr=%q, want exit 1 (non-usage)", code, err, errBuf.String())
	}

	// Mid-line template error must not emit partial output before failing with exit 2.
	var buf bytes.Buffer
	errBuf.Reset()
	a = &App{Version: "test", Out: &buf, Err: &errBuf, Store: st}
	err = a.dispatch(t.Context(), []string{"ls", "--format", "{{.ID}} {{.NoSuchField}}"})
	if !errors.As(err, new(usageError)) || buf.Len() != 0 {
		t.Fatalf("ls --format bad field: out=%q err=%v, want empty stdout and usageError", buf.String(), err)
	}
}

func TestAuditExitCodeWithWriteError(t *testing.T) {
	var errBuf bytes.Buffer
	a := &App{Version: "test", Out: &bytes.Buffer{}, Err: &errBuf, json: true}
	code := a.exit(t.Context(), exitCode(exitUpdateAvailable), errors.New("broken pipe"))
	var env struct {
		Error struct {
			Kind    string `json:"kind"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if code != 1 || json.Unmarshal(errBuf.Bytes(), &env) != nil || env.Error.Kind != kindIO {
		t.Fatalf("exit(exitCode(3), werr): code=%d stderr=%q, want exit 1 kindIO", code, errBuf.String())
	}

	// exitCodeForRemote must not drop a joined write error.
	joined := errors.Join(errors.New("remote failed"), errors.New("write streamed output: full"))
	if got := exitCodeForRemote(joined); got != joined {
		t.Fatalf("exitCodeForRemote(joined) = %v, want unchanged", got)
	}
}

func TestAuditCompletionEdges(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	if err := st.SaveNew(&session.Session{
		ID: "20260101-120000", Name: "worker", Backend: "ssh", Profile: "bench",
		Labels: []string{"role=worker"}, Created: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	a := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: st}

	// Bare "-" is a positional operand, ending options for ssh and advancing cp's positional count.
	if got, err := a.completionCandidates("", []string{"ssh", "-"}); err != nil || len(got) != 0 {
		t.Errorf("ssh - candidates = %v, %v; want empty", got, err)
	}
	if got, err := a.completionCandidates("", []string{"cp", "-", "worker:/x"}); err != nil || len(got) != 0 {
		t.Errorf("cp - worker:/x candidates = %v, %v; want empty", got, err)
	}

	// Combined short boolean flags record leading booleans in used (stats -aw includes --all).
	if got, err := a.completionCandidates("", []string{"stats", "-aw"}); err != nil || len(got) != 0 {
		t.Errorf("stats -aw candidates = %v, %v; want empty", got, err)
	}

	// Store-reading completion branches respect StateDirErr when storeFromEnv is true.
	t.Setenv("XDG_STATE_HOME", "relative/state")
	aEnv := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: st, storeFromEnv: true}
	for _, tc := range []struct {
		prefix string
		words  []string
	}{
		{"name=", []string{"ls", "--filter"}},
		{"label=", []string{"ls", "--filter"}},
		{"", []string{"batch", "--label"}},
		{"", []string{"compose", "--template"}},
	} {
		if _, err := aEnv.completionCandidates(tc.prefix, tc.words); err == nil {
			t.Errorf("completionCandidates(%q, %v) with relative XDG_STATE_HOME succeeded, want error", tc.prefix, tc.words)
		}
	}
}

func TestAuditRunNoHoldFalseNonGrok(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("SORTIE_NO_HOLD", "")
	if _, err := parseRunFlags([]string{"--backend=ssh", "--host=box", "--no-hold=false", "shell"}); !errors.As(err, new(usageError)) {
		t.Fatalf("--no-hold=false on ssh = %v, want usageError", err)
	}
	f, err := parseRunFlags([]string{"--backend=grok", "--no-hold=false", "shell"})
	if err != nil || f.noHold {
		t.Fatalf("--no-hold=false on grok = %+v, %v; want noHold=false", f, err)
	}
}

func TestAuditCacheDirRejectsRelativeHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix HOME test")
	}
	t.Setenv("XDG_CACHE_HOME", "")
	if err := os.Unsetenv("XDG_CACHE_HOME"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", "relative/home")
	if d, err := cacheDir(); err == nil {
		t.Fatalf("cacheDir with relative HOME and unset XDG_CACHE_HOME = %q, want error", d)
	}
}
