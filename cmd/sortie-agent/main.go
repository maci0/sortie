// Command sortie-agent is an opt-in, zero-dependency SSH-stdio guest helper
// and optional resident daemon invoked by sortie when SORTIE_AGENT is configured.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/maci0/sortie/internal/agent"
)

var version = "dev"

func defaultAgentPaths() (sock, stateDir string) {
	home, err := os.UserHomeDir()
	if err != nil {
		stateDir = filepath.Join(os.TempDir(), fmt.Sprintf("sortie-agent-%d", os.Getuid()))
		return filepath.Join(stateDir, "daemon.sock"), stateDir
	}
	stateDir = filepath.Join(home, ".sortie", "agent")
	return filepath.Join(stateDir, "daemon.sock"), stateDir
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sortie-agent --stdio | --daemon [--sock PATH] [--state-dir PATH] | --proxy [--sock PATH] | --version")
		os.Exit(2)
	}
	defSock, defState := defaultAgentPaths()
	switch os.Args[1] {
	case "--version":
		fmt.Println("sortie-agent", version)
	case "--stdio":
		if len(os.Args) != 2 {
			fmt.Fprintln(os.Stderr, "usage: sortie-agent --stdio")
			os.Exit(2)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		done := make(chan error, 1)
		go func() {
			done <- agent.NewServer(version).Serve(ctx, os.Stdin, os.Stdout)
		}()
		var err error
		select {
		case err = <-done:
		case <-ctx.Done():
			select {
			case err = <-done:
			case <-time.After(100 * time.Millisecond):
			}
		}
		if err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "sortie-agent:", err)
			os.Exit(1)
		}
	case "--daemon":
		fs := flag.NewFlagSet("sortie-agent --daemon", flag.ContinueOnError)
		sock := fs.String("sock", defSock, "Unix socket path")
		stateDir := fs.String("state-dir", defState, "daemon state directory")
		if err := fs.Parse(os.Args[2:]); err != nil || fs.NArg() != 0 {
			os.Exit(2)
		}
		signal.Ignore(syscall.SIGHUP)
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := agent.NewDaemon(version, *sock, *stateDir).Run(ctx); err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "sortie-agent:", err)
			os.Exit(1)
		}
	case "--proxy":
		fs := flag.NewFlagSet("sortie-agent --proxy", flag.ContinueOnError)
		sock := fs.String("sock", defSock, "Unix socket path")
		if err := fs.Parse(os.Args[2:]); err != nil || fs.NArg() != 0 {
			os.Exit(2)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := agent.ProxyStdio(ctx, *sock, os.Stdin, os.Stdout); err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "sortie-agent:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: sortie-agent --stdio | --daemon [--sock PATH] [--state-dir PATH] | --proxy [--sock PATH] | --version")
		os.Exit(2)
	}
}
