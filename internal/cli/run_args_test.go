package cli

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
)

// run takes OPTIONS, then PROFILE, then the profile's arguments verbatim: a token after PROFILE that
// looks like a sortie flag, or a "--", belongs to the profile.
func TestRunPositionalProfile(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "")
	for _, tc := range []struct {
		args        []string
		profile     string // session.Profile: "" is gauntlet
		profileFile string
		rest        []string
	}{
		{[]string{"gauntlet"}, "", "", nil},
		{[]string{"shell"}, remote.ProfileShell, "", nil},
		{[]string{"--backend=ssh", "--host=box", "k0s", "a", "b"}, remote.ProfileK0s, "", []string{"a", "b"}},
		{[]string{"gauntlet", "--backend", "x", "--detach", "-d", "--help"}, "", "", []string{"--backend", "x", "--detach", "-d", "--help"}},
		{[]string{"gauntlet", "--", "-r", "project"}, "", "", []string{"--", "-r", "project"}},
		{[]string{"--", "nomad", "x"}, remote.ProfileNomad, "", []string{"x"}},
		{[]string{"./join.sh", "a b", "-o", "json"}, remote.ProfileCustom, "./join.sh", []string{"a b", "-o", "json"}},
		{[]string{"/abs/path/run"}, remote.ProfileCustom, "/abs/path/run", nil},
	} {
		f, err := parseRunFlags(tc.args)
		if err != nil {
			t.Errorf("parseRunFlags(%q): %v", tc.args, err)
			continue
		}
		if f.profile != tc.profile || f.profileFile != tc.profileFile || !slices.Equal(f.gauntlet, tc.rest) || f.detach || f.help {
			t.Errorf("parseRunFlags(%q) = profile %q file %q args %q detach %v help %v; want %q %q %q", tc.args,
				f.profile, f.profileFile, f.gauntlet, f.detach, f.help, tc.profile, tc.profileFile, tc.rest)
		}
	}
	if f, err := parseRunFlags([]string{"--backend=ssh", "--host=box", "gauntlet"}); err != nil || f.backend != "ssh" || f.host != "box" {
		t.Errorf("options before PROFILE: %+v, %v", f, err)
	}
}

func TestRunDetachShort(t *testing.T) {
	for _, args := range [][]string{{"-d", "shell"}, {"--detach", "shell"}} {
		if f, err := parseRunFlags(args); err != nil || !f.detach {
			t.Errorf("parseRunFlags(%q) = detach %v, %v", args, f.detach, err)
		}
	}
	if _, err := parseRunFlags([]string{"-d=yes", "shell"}); err == nil || !strings.Contains(err.Error(), "--detach expects true or false") {
		t.Errorf("-d=yes: %v, want true or false", err)
	}
}

// -e KEY copies KEY from sortie's environment; a value on argv, an unset or empty KEY, and a value
// the env file cannot carry are usage errors that never echo a value.
func TestRunEnvKey(t *testing.T) {
	t.Setenv("SORTIE_TEST_TOKEN", "tok")
	t.Setenv("SORTIE_TEST_EMPTY", "")
	t.Setenv("SORTIE_TEST_NL", "a\nb")
	f, err := parseRunFlags([]string{"-e", "SORTIE_TEST_TOKEN", "-e=SORTIE_TEST_TOKEN", "--env", "PATH", "k0s"})
	if err != nil || !slices.Equal(f.env, []string{"SORTIE_TEST_TOKEN", "SORTIE_TEST_TOKEN", "PATH"}) {
		t.Fatalf("-e: %q, %v", f.env, err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-e", "SORTIE_TEST_TOKEN=hunter2", "k0s"}, "use -e NAME or --env-file"},
		{[]string{"-e=SORTIE_TEST_TOKEN=hunter2", "k0s"}, "use -e NAME or --env-file"},
		{[]string{"-e", "SORTIE_TEST_UNSET", "k0s"}, "SORTIE_TEST_UNSET is unset or empty"},
		{[]string{"-e", "SORTIE_TEST_EMPTY", "k0s"}, "SORTIE_TEST_EMPTY is unset or empty"},
		{[]string{"-e", "SORTIE_TEST_NL", "k0s"}, "line break"},
		{[]string{"-e", "1BAD", "k0s"}, "not a variable name"},
		{[]string{"-e"}, "needs a value"},
		{[]string{"-e", "SORTIE_TEST_TOKEN", "shell"}, "not shell"},
	} {
		_, err := parseRunFlags(tc.args)
		if _, ok := errors.AsType[usageError](err); !ok || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parseRunFlags(%q) = %v, want a usage error with %q", tc.args, err, tc.want)
		}
		if err != nil && (strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "tok")) {
			t.Errorf("parseRunFlags(%q) error carries a value: %v", tc.args, err)
		}
	}
}

func TestRunProfileErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "run needs a PROFILE"},
		{[]string{"--detach"}, "run needs a PROFILE"},
		{[]string{"--"}, "run needs a PROFILE"},
		{[]string{"nope"}, "unknown profile"},
		{[]string{"custom"}, "unknown profile"},
		{[]string{""}, "unknown profile"},
		{[]string{"--profile=k0s"}, "unknown flag"},
		{[]string{"--profile-file=x.sh"}, "unknown flag"},
		{[]string{"-x", "shell"}, "unknown flag"},
		{[]string{"shell", "x"}, "takes no arguments"},
		{[]string{"--env-file=e", "shell"}, "not shell"},
		{[]string{"--image=alpine", "gauntlet"}, "for script profiles"},
		{[]string{"--image=alpine", "shell"}, "for script profiles"},
		{[]string{"--image=alpine", "docker"}, "docker profile runs on the host"},
		{[]string{"docker", "alpine"}, "takes no arguments"},
		{[]string{"--image=alpine", "gust"}, "gust profile runs on the host"},
		{[]string{"--rm", "gust"}, "--keep conflicts"},
		{[]string{"gust", "x"}, "takes no arguments"},
		{[]string{"--image=-v/:/x", "k0s"}, "container image"},
	} {
		_, err := parseRunFlags(tc.args)
		if _, ok := errors.AsType[usageError](err); !ok || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parseRunFlags(%q) = %v, want a usage error with %q", tc.args, err, tc.want)
		}
	}
	if f, err := parseRunFlags([]string{"--help"}); err != nil || !f.help {
		t.Errorf("run --help without PROFILE: %+v, %v", f, err)
	}
}

// up is gone: any spelling exits 2 naming run and its shape, before anything else is checked.
func TestUpRemoved(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	for _, args := range [][]string{{"up"}, {"up", "--profile=shell"}, {"up", "--help"}, {"up", "--detach", "-o", "json"}, {"help", "up"}} {
		out, errOut, code := runJSON(t, st, args...)
		if code != 2 || out != "" || !strings.Contains(errOut, "sortie run [OPTIONS] PROFILE [ARGS...]") {
			t.Errorf("%q: exit %d stdout %q stderr %q, want exit 2 naming run", args, code, out, errOut)
		}
	}
}

// A launch waits on the channel its session records. Records written before tailcat have none for ntfy.
func TestRecordedRendezvous(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		flag     string
		backend  string
		recorded string
		want     backend.Rendezvous
	}{
		{"", "grok", "boot", &backend.BootRendezvous{}},
		{"", "agy", "tailcat", &backend.TailcatRendezvous{}},
		{"tailcat", "grok", "tailcat", &backend.TailcatRendezvous{}},
		{"boot", "grok", "boot", &backend.BootRendezvous{}},
		{"ntfy", "grok", "", backend.NtfyRendezvous{}},
		{"gitref", "grok", "gitref", backend.GitRefRendezvous{}},
		{"tailnet", "grok", "tailnet", backend.TailnetRendezvous{}},
		{"", "ssh", "", backend.NtfyRendezvous{}},
	} {
		got := recordedRendezvous(tc.flag, tc.backend, tc.backend != "ssh")
		if got != tc.recorded {
			t.Errorf("--rendezvous=%s on %s: recorded %q, want %q", tc.flag, tc.backend, got, tc.recorded)
		}
		if rv := (&App{}).rendezvous(&session.Session{Rendezvous: got}, nil); reflect.TypeOf(rv) != reflect.TypeOf(tc.want) {
			t.Errorf("%q waits on %T, want %T", got, rv, tc.want)
		}
	}
}

func TestRunRendezvousFlag(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "")
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "1")
	for _, tc := range []struct {
		args    []string
		want    string
		wantErr string
	}{
		{[]string{"--rendezvous=gitref", "shell"}, "gitref", ""},
		{[]string{"--rendezvous=tailnet", "shell"}, "tailnet", ""},
		{[]string{"--rendezvous=boot", "shell"}, "boot", ""},
		{[]string{"--backend=agy", "--rendezvous=tailnet", "shell"}, "", "requires Grok"},
		{[]string{"--backend=agy", "--rendezvous=gitref", "shell"}, "gitref", ""},
		{[]string{"shell"}, "", ""},
		{[]string{"--rendezvous", "ntfy", "shell"}, "ntfy", ""},
		{[]string{"--backend=agy", "--rendezvous=tailcat", "shell"}, "tailcat", ""},
		{[]string{"--backend=agy", "--rendezvous=boot", "shell"}, "", "requires Grok"},
		{[]string{"--rendezvous=carrier-pigeon", "shell"}, "", "--rendezvous expects tailcat, ntfy, gitref, tailnet or boot"},
		{[]string{"--backend=ssh", "--host=h", "--rendezvous=gitref", "shell"}, "", "for cloud backends"},
	} {
		f, err := parseRunFlags(tc.args)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%q: err = %v, want %q", tc.args, err, tc.wantErr)
			}
			continue
		}
		if err != nil || f.rendezvous != tc.want {
			t.Errorf("%q: rendezvous = %q, %v; want %q", tc.args, f.rendezvous, err, tc.want)
		}
	}
}
