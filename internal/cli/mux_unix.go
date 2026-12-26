//go:build unix

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

const muxProcessName = "sortie-ssh-mux"

// muxExe is a test seam matching monitorExe.
var muxExe = os.Executable

func (a *App) muxSocketPath() (string, error) {
	sock, err := vm.MuxSocket(os.Getenv("XDG_RUNTIME_DIR"), a.Store.Dir)
	if err != nil {
		return "", usageError{err.Error()}
	}
	if sock == "" {
		return "", errors.New("SSH mux is disabled by SORTIE_MUX")
	}
	return sock, nil
}

func muxMain(ctx context.Context, args []string) int {
	idle := 10 * time.Minute
	if len(args) >= 2 && args[0] == "--idle" {
		d, err := time.ParseDuration(args[1])
		if err != nil || d <= 0 {
			return 1
		}
		idle = d
		args = args[2:]
	}
	if len(args) != 1 {
		return 1
	}
	sock := args[0]
	l, err := listenPrivateAs(ctx, sock, "sortie mux")
	if err != nil {
		return 1
	}
	defer os.Remove(sock)
	if err := vm.ServeMux(ctx, l, idle); err != nil {
		return 1
	}
	return 0
}

func (a *App) muxStart(ctx context.Context, idle time.Duration, foreground bool) error {
	sock, err := a.muxSocketPath()
	if err != nil {
		return err
	}
	if conns, err := vm.MuxStatus(ctx, sock); err == nil {
		return a.printMuxOutput(muxOutput{Running: true, Socket: sock, Connections: conns})
	}
	if foreground {
		l, err := listenPrivateAs(ctx, sock, "sortie mux")
		if err != nil {
			return fmt.Errorf("listen on %s: %w", textbound.DisplayPath(sock), textbound.RedactFSErr(err))
		}
		defer os.Remove(sock)
		if a.json {
			if err := a.emit(muxOutput{Running: true, Socket: sock, Connections: []vm.MuxConnInfo{}}); err != nil {
				l.Close()
				return err
			}
		} else {
			a.step("mux serving on %s", textbound.DisplayPath(sock))
		}
		return vm.ServeMux(ctx, l, idle)
	}
	exe, err := muxExe()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--idle", idle.String(), sock)
	cmd.Args[0] = muxProcessName
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err == nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = devNull, devNull, devNull
		defer devNull.Close()
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start SSH mux daemon: %w", err)
	}
	go cmd.Wait()
	deadline := time.Now().Add(5 * time.Second)
	delay := 25 * time.Millisecond
	for time.Now().Before(deadline) {
		if conns, err := vm.MuxStatus(ctx, sock); err == nil {
			return a.printMuxOutput(muxOutput{Running: true, Socket: sock, Connections: conns})
		}
		if err := a.sleep(ctx, delay); err != nil {
			return err
		}
		delay = min(delay*2, 250*time.Millisecond)
	}
	return fmt.Errorf("SSH mux daemon did not start on %s", textbound.DisplayPath(sock))
}

func (a *App) muxStatus(ctx context.Context) error {
	sock, err := a.muxSocketPath()
	if err != nil {
		return err
	}
	conns, err := vm.MuxStatus(ctx, sock)
	if errors.Is(err, vm.ErrMuxNotRunning) {
		return a.printMuxOutput(muxOutput{Running: false, Socket: sock})
	}
	if err != nil {
		return err
	}
	return a.printMuxOutput(muxOutput{Running: true, Socket: sock, Connections: conns})
}

func (a *App) muxStop(ctx context.Context) error {
	sock, err := a.muxSocketPath()
	if err != nil {
		return err
	}
	err = vm.MuxStop(ctx, sock)
	if errors.Is(err, vm.ErrMuxNotRunning) {
		return a.printMuxOutput(muxOutput{Running: false, Socket: sock})
	}
	if err != nil {
		return err
	}
	return a.printMuxOutput(muxOutput{Running: false, Socket: sock})
}

func configureMuxFromEnv() error {
	sock, err := vm.MuxSocket(os.Getenv("XDG_RUNTIME_DIR"), session.DefaultStore().Dir)
	if err != nil {
		return usageError{err.Error()}
	}
	vm.SetMuxSocket(sock)
	return nil
}
