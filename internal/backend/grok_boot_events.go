package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/maci0/sortie/internal/textbound"
)

const (
	grokBootMethod = "AttachBackgroundComposerLogs"
	// The boot stream repeats every event since the agent was created and then stays open, so
	// bootEventsPause without a message ends the read. bootEventsMax bounds it.
	bootEventsPause = time.Second
	bootEventsMax   = 8 * time.Second
	// maxBootReasonBytes caps the reason Grok gives.
	maxBootReasonBytes = 300
)

// grokBootMessage has the parts of a boot message that explain a failure. Its command output is left out:
// it can hold secrets.
type grokBootMessage struct {
	Event struct {
		Event struct {
			InstallExitCode json.Number `json:"installExitCode"`
			StartExitCode   json.Number `json:"startExitCode"`
		} `json:"event"`
	} `json:"event"`
	Status *struct {
		Creating *struct {
			Phase    string `json:"phase"`
			SlowStep struct {
				Name string `json:"name"`
			} `json:"slowStep"`
		} `json:"creating"`
		Failed *struct {
			Reason      string `json:"reason"`
			ErrorReason string `json:"errorReason"`
		} `json:"failed"`
		Terminated *struct {
			Reason string `json:"reason"`
		} `json:"terminated"`
	} `json:"updatedStatus"`
}

// bootTrouble returns what Grok's boot events say about an agent whose VM gave no address, or "" if they
// show no trouble or cannot be read: docs/labs/grok-protobuf-api.md#boot-events. topic is kept out of the
// text, since it is a secret.
func bootTrouble(ctx context.Context, agent, topic string) string {
	ctx, cancel := context.WithTimeout(ctx, bootEventsMax)
	defer cancel()
	body, err := openGrokStream(ctx, grokBootMethod, map[string]string{"bcId": agent})
	if err != nil {
		return ""
	}
	defer body.Close()
	var status, install, start string
	pause := time.AfterFunc(bootEventsMax, cancel)
	defer pause.Stop()
	for {
		data, err := readGrokFrame(body)
		if err != nil {
			break
		}
		pause.Reset(bootEventsPause)
		var m grokBootMessage
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if code, err := m.Event.Event.InstallExitCode.Int64(); err == nil {
			install = commandTrouble("install", code)
		}
		if code, err := m.Event.Event.StartExitCode.Int64(); err == nil {
			start = commandTrouble("start", code)
		}
		if s := m.Status; s != nil {
			switch {
			case s.Failed != nil:
				status = bootReason("Grok says the VM failed", s.Failed.Reason, s.Failed.ErrorReason)
			case s.Terminated != nil:
				status = bootReason("Grok says the VM was terminated", s.Terminated.Reason)
			case s.Creating != nil:
				status = bootReason("Grok is still creating the VM", strings.TrimPrefix(s.Creating.Phase, "POD_CREATING_PHASE_"), s.Creating.SlowStep.Name)
			default:
				status = ""
			}
		}
	}
	found := slices.DeleteFunc([]string{status, install, start}, func(s string) bool { return s == "" })
	text := strings.Join(found, "; ")
	if topic != "" {
		text = strings.ReplaceAll(text, topic, "[redacted]")
	}
	return text
}

func commandTrouble(name string, code int64) string {
	if code == 0 {
		return ""
	}
	return fmt.Sprintf("the %s command of the Grok environment ended with exit code %d", name, code)
}

func bootReason(what string, reasons ...string) string {
	reasons = slices.DeleteFunc(reasons, func(s string) bool { return s == "" })
	if len(reasons) == 0 {
		return what
	}
	return fmt.Sprintf("%s: %q", what, textbound.TruncateBytes([]byte(textbound.SingleLine(strings.Join(reasons, ", "))), maxBootReasonBytes))
}
