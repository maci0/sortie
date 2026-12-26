package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestParseRunFlags(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "")
	f, err := parseRunFlags([]string{"--backend", "ssh", "--host=me@box", "--detach", "--keep", "gauntlet", "-j", "10", "--push"})
	if err != nil {
		t.Fatal(err)
	}
	if f.backend != "ssh" || f.host != "me@box" || !f.detach || !f.keep || strings.Join(f.gauntlet, " ") != "-j 10 --push" {
		t.Errorf("parsed %+v", f)
	}
	f, err = parseRunFlags([]string{"--detach", "gauntlet", "-r", "project", "--keep"})
	if err != nil || !f.detach || f.keep || strings.Join(f.gauntlet, " ") != "-r project --keep" {
		t.Errorf("after PROFILE: %+v, %v", f, err)
	}
	if f, _ := parseRunFlags([]string{"gauntlet"}); f.backend != defaultBackend {
		t.Errorf("default backend %q", f.backend)
	}
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "1")
	t.Setenv("SORTIE_BACKEND", "agy")
	if f, _ := parseRunFlags([]string{"gauntlet"}); f.backend != "agy" {
		t.Errorf("SORTIE_BACKEND ignored: %q", f.backend)
	}
	t.Setenv("SORTIE_BACKEND", " agy ")
	if f, _ := parseRunFlags([]string{"gauntlet"}); f.backend != "agy" {
		t.Errorf("padded SORTIE_BACKEND not trimmed: %q", f.backend)
	}
	// An explicit empty value is a mistake, not "use the default".
	for _, bad := range [][]string{
		{"--bogus", "gauntlet"}, {"--backend"}, {"--detach=yes", "gauntlet"}, {"--host=box", "gauntlet"}, // host needs ssh
		{"--backend=", "gauntlet"}, {"--backend", " ", "gauntlet"}, {"--host=", "gauntlet"},
	} {
		if _, err := parseRunFlags(bad); err == nil {
			t.Errorf("parseRunFlags(%q) succeeded", bad)
		}
	}
}

func TestNewDeployKey(t *testing.T) {
	priv, pub, err := newDeployKey("1207-150000")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(priv), "-----BEGIN OPENSSH PRIVATE KEY-----") || !strings.HasPrefix(pub, "ssh-ed25519 ") {
		t.Errorf("key pair %q / %q", priv[:40], pub)
	}
	signer, err := ssh.ParsePrivateKey(priv)
	if err != nil {
		t.Fatalf("deploy key does not parse: %v", err)
	}
	if got := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))); got != strings.TrimSpace(pub) {
		t.Errorf("deploy key pair mismatch: private key public half %q, pub %q", got, pub)
	}
	_, pub2, err := newDeployKey("1207-150000")
	if err != nil {
		t.Fatal(err)
	}
	if pub2 == pub {
		t.Error("two deploy keys are identical")
	}
}

func TestExtraArgsRejected(t *testing.T) {
	app := &App{Out: io.Discard, Err: io.Discard}
	for _, args := range [][]string{
		{"wait", "--interval", "10ms", "id1", "id2"},
		{"rm", "id1", "id2"},
		{"ls", "id1"},
		{"version", "extra"},
		{"help", "extra"},
		{"update", "--check", "extra"},
	} {
		if err := app.dispatch(context.Background(), args); err == nil {
			t.Errorf("dispatch %q succeeded; want a rejection", args)
		}
	}
}

func TestParseRunFlagsMessage(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "")
	f, err := parseRunFlags([]string{"--message", "install wine\nuse python 3.12", "gauntlet", "-j", "4"})
	if err != nil || f.message != "install wine\nuse python 3.12" || strings.Join(f.gauntlet, " ") != "-j 4" {
		t.Fatalf("parsed %+v, %v", f, err)
	}
	for _, bad := range [][]string{
		{"--backend=ssh", "--host=box", "--message=hi", "gauntlet"}, // no agent to read it
		{"--message=\x1b[2Jclear"},
		{"--message="},
		{"--message=" + strings.Repeat("x", 4001)},
	} {
		if _, err := parseRunFlags(bad); err == nil {
			t.Errorf("parseRunFlags(%.40q) accepted", bad)
		} else if _, ok := errors.AsType[usageError](err); !ok {
			t.Errorf("parseRunFlags(%.40q) = %v, want a usage error", bad, err)
		}
	}
}
