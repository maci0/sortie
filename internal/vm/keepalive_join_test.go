package vm

import (
	"testing"
	"time"
)

// Close must return only after the keepalive goroutine exits. kaDone is the
// join signal Dial wires; this hand-built VM mirrors it. Returning earlier would
// leak one goroutine (and its in-flight SendRequest) per closed connection.
func TestCloseJoinsKeepalive(t *testing.T) {
	v := &VM{ssh: rawSSHClient(t, nil), done: make(chan struct{}), kaDone: make(chan struct{})}
	// The goroutine reads DialSleep first, so holding its lock keeps it from
	// exiting. Left alone it exits before Close returns, joined or not.
	dialSleepMu.Lock()
	go v.keepalive(10*time.Millisecond, 1000)

	closed := make(chan struct{})
	go func() {
		v.Close()
		close(closed)
	}()
	early := false
	select {
	case <-closed:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	dialSleepMu.Unlock()
	if early {
		t.Fatal("Close returned while the keepalive goroutine was running")
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	// A second Close is a no-op join, not a deadlock or panic.
	v.Close()
}
