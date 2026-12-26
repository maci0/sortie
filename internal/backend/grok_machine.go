package backend

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/maci0/sortie/internal/session"
)

// Grok's API reads and writes text files on an agent's VM as its login user, without SSH and before
// tailcat runs: docs/labs/grok-sidebar-api.md. The methods are undocumented, so every caller has another
// way to go on without them.

var (
	// errNoMachine marks an agent whose VM has not started yet or is gone. The API does not tell them apart.
	errNoMachine = errors.New("the agent has no running VM")
	// errNoMachineFile marks a path that does not exist on a running VM.
	errNoMachineFile = errors.New("no such file on the VM")
)

// machineErr names the answers that a starting VM gives.
func machineErr(err error) error {
	status, ok := errors.AsType[*rpcStatusError](err)
	if !ok {
		return err
	}
	for reason, named := range map[string]error{
		"machineFileReason=FILE_NOT_FOUND": errNoMachineFile,
		"MACHINE_NOT_PROVISIONED":          errNoMachine,
		"pod not found":                    errNoMachine,
		"NO_VM_CONNECTION_INFO_YET":        errNoMachine,
	} {
		if strings.Contains(status.Body, reason) {
			return named
		}
	}
	return err
}

// machineRefused reports an error of the calls below that asking again will not change. The login can be
// renewed. A Connect not_found is about the agent, its VM or a file, each of which can be unknown for a moment
// after a launch, while a method that Grok removed answers 404 without that code.
func machineRefused(err error) bool {
	status, ok := errors.AsType[*rpcStatusError](err)
	return ok && status.Code < 500 && status.Code != http.StatusTooManyRequests &&
		status.Code != http.StatusUnauthorized && !strings.Contains(status.Body, `"code":"not_found"`) && !grokAgentMissing(err)
}

func readMachineFile(ctx context.Context, agent, path string) (string, error) {
	var file struct {
		Content string `json:"content"`
	}
	err := rpc(ctx, "ReadMachineTextFile", map[string]string{"bcId": agent, "path": path}, &file)
	return file.Content, machineErr(err)
}

func writeMachineFile(ctx context.Context, agent, path, content string) error {
	return machineErr(rpc(ctx, "WriteMachineTextFile", map[string]string{"bcId": agent, "path": path, "content": content}, nil))
}

// How far a launch got, by its bootstrap's log. The text completes "the launch stopped here: ...".
const (
	bootNoVM      = "the VM has not started"
	bootNoSetup   = "the VM runs, but its SSH server has not started"
	bootNoAddress = "the SSH setup has started, but tailcat has no address"
)

// bootLogAddr is the address in tailcat's log, matched as the bootstrap's tc_addr does.
var bootLogAddr = regexp.MustCompile(`tc[A-Za-z0-9_-]{40,}`)

// bootLogPath is tailcat's log in the bootstrap directory for topic.
func bootLogPath(topic string) string { return "/tmp/tc-" + bootTopicTag(topic) + ".current/tc.log" }

// bootLockPath is the file the bootstrap for topic opens first. It stays when the bootstrap fails.
func bootLockPath(topic string) string { return "/tmp/tc-" + bootTopicTag(topic) + ".lock" }

// setupNeverRan reports that the agent's VM runs and the bootstrap for topic never did. It is false if
// the API does not tell.
func setupNeverRan(ctx context.Context, agent, topic string) bool {
	_, err := readMachineFile(ctx, agent, bootLockPath(topic))
	return errors.Is(err, errNoMachineFile)
}

// readBootLog reads the VM's address from the bootstrap's log, or else how far the launch got. An error
// means the API did not answer the question. unusable tells that it never will.
func readBootLog(ctx context.Context, agent, topic string) (addr, stage string, unusable bool, err error) {
	text, err := readMachineFile(ctx, agent, bootLogPath(topic))
	switch {
	case errors.Is(err, errNoMachine):
		return "", bootNoVM, false, nil
	case errors.Is(err, errNoMachineFile):
		return "", bootNoSetup, false, nil
	case err != nil:
		return "", "", machineRefused(err), err
	}
	if addr = bootLogAddr.FindString(text); addr == "" {
		return "", bootNoAddress, false, nil
	}
	return addr, "", false, nil
}

// Wake pokes a Grok VM via a /proc/uptime read without starting an agent turn
// or fetching machine credentials.
func (grok) Wake(ctx context.Context, s *session.Session) error {
	if s.Agent == "" {
		return errors.New("session has no Grok agent ID")
	}
	if _, err := readMachineFile(ctx, s.Agent, "/proc/uptime"); err != nil && !errors.Is(err, errNoMachineFile) {
		return fmt.Errorf("wake agent %s: %w", s.Agent, err)
	}
	return nil
}

// Pause ends a Grok agent's active turn without deleting or archiving the VM.
func (grok) Pause(ctx context.Context, s *session.Session) error {
	if s.Agent == "" {
		return errors.New("session has no Grok agent ID")
	}
	if err := rpc(ctx, "PauseBackgroundComposer", map[string]string{"bcId": s.Agent}, nil); err != nil {
		return fmt.Errorf("pause agent %s: %w", s.Agent, err)
	}
	return nil
}
