package cli

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestPortReconnectBackoff(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	want := []time.Duration{1, 2, 4, 8, 16, 30, 30}
	var sleeps []time.Duration
	a := &App{Sleep: func(ctx context.Context, d time.Duration) error {
		sleeps = append(sleeps, d/time.Second)
		if len(sleeps) == len(want) {
			cancel()
		}
		return ctx.Err()
	}}
	if err := a.forwardPort(ctx, &session.Session{ID: "1207-120000"}, listener.Addr().String(), "127.0.0.1:80", true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !slices.Equal(sleeps, want) {
		t.Fatalf("backoff seconds = %v, want %v", sleeps, want)
	}
}

func TestSupervisorStartupConfigEscapesPaths(t *testing.T) {
	const exe = `/path with spaces/sortie%"$\<&`
	const state = `/state with spaces/"%$`
	const search = `/opt/a b%"$\<&:/usr/bin`
	unit := startupConfig("linux", exe, state, search)
	for _, want := range []string{
		`ExecStart=:/bin/sh -c "exec \"$1\" supervisor start" sortie-supervisor "/path with spaces/sortie%%\"$\\<&"`,
		`Environment="XDG_STATE_HOME=/state with spaces/\"%%$"`,
		`Environment="PATH=/opt/a b%%\"$\\<&:/usr/bin"`,
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit missing %q: %s", want, unit)
		}
	}
	d := xml.NewDecoder(strings.NewReader(startupConfig("darwin", exe, state, search)))
	var got []string
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if elem, ok := token.(xml.StartElement); ok && elem.Name.Local == "string" {
			var value string
			if err := d.DecodeElement(&value, &elem); err != nil {
				t.Fatal(err)
			}
			got = append(got, value)
		}
	}
	if want := []string{startupLabel, exe, "supervisor", "start", state, search}; !slices.Equal(got, want) {
		t.Fatalf("startup plist arguments = %q, want %q", got, want)
	}
}

func TestRestartRetriesConfig(t *testing.T) {
	for value, want := range map[string]int{"": 3, "1": 1, "20": 20, "0": 0, "21": 0, "bad": 0} {
		t.Setenv("SORTIE_RESTART_RETRIES", value)
		got, err := restartRetries()
		if got != want || (err != nil) != (want == 0) {
			t.Errorf("retries for %q = %d, %v", value, got, err)
		}
	}
}

// PATH can change between two enables, and entries of older versions have none. Neither is another installation.
func TestStartupPathIgnored(t *testing.T) {
	const search = `/opt/a b%"$\<&:/usr/bin`
	for goos, old := range map[string]string{
		"linux":  "Environment=\"XDG_STATE_HOME=/state\"\n\n[Install]\n",
		"darwin": "<key>XDG_STATE_HOME</key><string>/state</string></dict>\n<key>RunAtLoad</key>",
	} {
		config := startupConfig(goos, "/bin/sortie", "/state", search)
		if got := startupPath.ReplaceAllString(config, ""); got == config || !strings.Contains(got, old) {
			t.Errorf("%s without PATH: %s", goos, got)
		}
	}
}

func TestWriteXMLTextMatchesStdlib(t *testing.T) {
	cases := []string{
		"",
		"/usr/local/bin/sortie",
		`a<b>c&d"e'f` + "\t\n\r",
		"ctrl:\x00\x01\x0b\x0c\x1f\x7f",
		"bad:\xff\xfe\x80",
		"valid:\uFFFD\u00e9\U0001f680",
	}
	for _, s := range cases {
		var got, want strings.Builder
		writeXMLText(&got, s)
		if err := xml.EscapeText(&want, []byte(s)); err != nil {
			t.Fatalf("xml.EscapeText(%q): %v", s, err)
		}
		if got.String() != want.String() {
			t.Errorf("writeXMLText(%q) = %q, want %q", s, got.String(), want.String())
		}
	}
}
