package cli

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// Ctrl-C must end the preflight while an ssh-agent accepts connections but never answers.
func TestInterruptEndsHungAgentCheck(t *testing.T) {
	for name, args := range map[string][]string{
		"doctor":       {"doctor", "--backend=ssh", "--host=127.0.0.1:1", "--profile=shell"},
		"run ssh":      {"run", "--backend=ssh", "--host=127.0.0.1:1", "--dry-run", "shell"},
		"run provider": {"run", "--backend=provider", "--provider=fake", "--dry-run", "shell"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("SORTIE_SSH_KEY", filepath.Join(home, "no-such-key"))
			t.Chdir(t.TempDir())
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "sortie-provider-fake"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			dir, err := os.MkdirTemp(os.TempDir(), "sa") // short: socket paths cap near 108 bytes
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			ln, err := net.Listen("unix", filepath.Join(dir, "s"))
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("SSH_AUTH_SOCK", ln.Addr().String())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stop := make(chan struct{})
			t.Cleanup(func() { close(stop); _ = ln.Close() })
			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					go func() {
						defer conn.Close()
						_, _ = io.ReadFull(conn, make([]byte, 1))
						cancel() // the command now waits for the answer
						<-stop
					}()
				}
			}()
			var out, errOut bytes.Buffer
			app := &App{Out: &out, Err: &errOut, Store: session.Store{Dir: filepath.Join(home, "state")}}
			code := make(chan int, 1)
			go func() { code <- app.exit(ctx, app.dispatch(ctx, args), nil) }()
			select {
			case got := <-code:
				if got != 130 {
					t.Errorf("exit %d, want 130\n%s%s", got, &out, &errOut)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("still waiting for the agent 10 s after the interrupt")
			}
			if ctx.Err() == nil {
				t.Error("the agent was never asked")
			}
		})
	}
}
