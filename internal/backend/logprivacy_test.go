package backend

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/session"
)

// env.Log is cli's Err (shareable stderr, pasted into bug reports), so an
// intermediate backend warning gets cli's SingleLine+RedactHome shaping: no
// username-bearing home path, no forged lines. Reachable instance:
// prepareGrokEnv fails at the env RPC (grok login read), and Grok Provision
// warns and launches without it.
func TestGrokBootWarningRedactsLog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	oldToken := rpcToken
	rpcToken = func() (string, error) {
		return "", &os.PathError{Op: "open", Path: filepath.Join(home, ".grok", "auth.json"), Err: errors.New("no such file\nforged line")}
	}
	t.Cleanup(func() { rpcToken = oldToken })
	oldEndpoint := rpcEndpoint
	t.Cleanup(func() { rpcEndpoint = oldEndpoint })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	rpcEndpoint = srv.URL + "/"
	rpcHTTPClient = srv.Client()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "grok"), []byte("#!/bin/sh\nprintf '{\"bcId\":\"agent1\"}\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	oldTimeout := AddressTimeout
	AddressTimeout = 20 * time.Millisecond
	t.Cleanup(func() { AddressTimeout = oldTimeout })

	ntfySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(ntfySrv.Close)
	log := &bytes.Buffer{}
	s := &session.Session{ID: "20261208-120000", Backend: "grok", Repo: "o/r", Dir: t.TempDir(), Topic: "sortie-abc"}
	env := Env{
		PubKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		Log:    log, PrepareGrok: func() bool { return true },
		Rendezvous: NtfyRendezvous{&ntfy.Client{Base: ntfySrv.URL + "/", HTTP: ntfySrv.Client(), PollEvery: time.Millisecond}},
	}
	_ = (grok{}).Provision(context.Background(), s, env)
	got := log.String()
	if !strings.Contains(got, "could not prepare the Grok environment") {
		t.Fatalf("boot warning missing; log:\n%s", got)
	}
	if strings.Contains(got, home) {
		t.Errorf("boot warning leaks home path %q:\n%s", home, got)
	}
	if strings.Contains(got, "\nforged line") || strings.Contains(got, "\x1b[") {
		t.Errorf("boot warning carries raw peer text:\n%s", got)
	}
}

func TestGrokTokenRedactsHomePath(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice-secret-home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	_, err := grokToken()
	if err == nil {
		t.Fatal("grokToken without auth.json succeeded")
	}
	if !strings.Contains(err.Error(), "grok login") {
		t.Errorf("err = %q, want grok login context", err)
	}
	if strings.Contains(err.Error(), "alice-secret-home") || strings.Contains(err.Error(), home) {
		t.Errorf("grokToken error leaks home path: %q", err)
	}
}
