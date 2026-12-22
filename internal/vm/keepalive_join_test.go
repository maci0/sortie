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
	oldEvery, oldMisses := keepaliveEvery, keepaliveMisses
	keepaliveEvery, keepaliveMisses = 10*time.Millisecond, 1000
	defer func() { keepaliveEvery, keepaliveMisses = oldEvery, oldMisses }()
	go v.keepalive(keepaliveEvery, keepaliveMisses)

	closed := make(chan struct{})
	go func() {
		v.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	// Keepalive must have exited by the time Close returned.
	select {
	case <-v.kaDone:
	default:
		t.Fatal("keepalive goroutine still running after Close returned")
	}
	// A second Close is a no-op join, not a deadlock or panic.
	v.Close()
}
