package backend

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const grokStartMethod = "StartBackgroundComposerFromSnapshot"

func (g grok) launch(ctx context.Context, s *session.Session, prompt string) error {
	return g.launchAs(ctx, s, prompt, "bc-"+grokRequestID())
}

// launchAs starts the agent under id, which the caller may have derived a topic from. An error leaves
// s.Agent empty only if no agent can exist (ProvisionNotStarted).
func (grok) launchAs(ctx context.Context, s *session.Session, prompt, id string) error {
	if s.Agent != "" {
		return nil
	}
	if err := ctx.Err(); err != nil { // Ctrl-C during the preparation: nothing was sent
		return &ProvisionNotStarted{Err: fmt.Errorf("start Grok agent: %w", err)}
	}
	payload := grokStartPayload(s.Repo, s.Branch, prompt, id, grokRequestID(), grokRequestID())
	err := rpcPayload(ctx, grokStartMethod, "application/proto", payload, func(r io.Reader) error {
		body, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		composer := protoBytesField(body, 1)
		agent := string(protoBytesField(composer, 1))
		if agent == "" || textbound.HasControl(agent) {
			return errors.New("grok start response has no valid agent ID")
		}
		s.Agent = agent
		return nil
	})
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*ProvisionNotStarted](err); ok {
		return err
	}
	if status, ok := errors.AsType[*rpcStatusError](err); ok && status.Code/100 == 4 && strings.Contains(status.Body, "reached the limit") {
		return &ProvisionNotStarted{Err: errors.New("grok refused the agent: plan limit of running cloud agents reached; stop one with sortie rm")}
	}
	if status, ok := errors.AsType[*rpcStatusError](err); ok && (status.Code == http.StatusUnauthorized || status.Code == http.StatusForbidden) {
		return &ProvisionNotStarted{Err: fmt.Errorf("start Grok agent: %w", err)}
	}
	if op, ok := errors.AsType[*net.OpError](err); ok && (op.Op == "dial" || op.Op == "proxyconnect") {
		return &ProvisionNotStarted{Err: fmt.Errorf("start Grok agent: %w", err)} // no connection, so nothing was sent
	}
	// The agent may exist, or appear after the lookup below, so the session keeps its ID for rollback and rm.
	s.Agent = id
	// Never repeat the create. Ctrl-C can land after Grok accepted it, so the lookup ignores the cancellation.
	probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), rpcTimeout)
	defer cancel()
	st, lookupErr := (grok{}).StatusErr(probe, s)
	if st == Running && ctx.Err() == nil {
		return nil
	}
	if status, ok := errors.AsType[*rpcStatusError](err); ok && status.Code/100 == 4 && status.Code != http.StatusRequestTimeout && grokAgentMissing(lookupErr) {
		s.Agent = "" // Grok refused the request, so no agent can appear later
		return &ProvisionNotStarted{Err: fmt.Errorf("start Grok agent: %w", err)}
	}
	return fmt.Errorf("start Grok agent: %w", err)
}

// The field numbers match the Connect protobuf request emitted by the Grok CLI
// for a fresh prompt from an existing branch.
func grokStartPayload(repo, branch, prompt, agentID, messageID, requestID string) []byte {
	repo = "github.com/" + repo

	model := appendProtoBytes(nil, 1, []byte("default"))
	model = appendProtoUint(model, 8, 0)
	source := appendProtoBytes(nil, 1, []byte("https://"+repo))
	source = appendProtoBytes(source, 2, []byte(branch))
	message := appendProtoBytes(nil, 1, []byte(prompt))
	message = appendProtoBytes(message, 2, []byte(messageID))
	message = appendProtoBytes(message, 8, []byte(prompt))
	kickoff := appendProtoBytes(nil, 1, message)
	kickoff = appendProtoUint(kickoff, 3, 1)

	b := appendProtoBytes(nil, 1, []byte(repo))
	b = appendProtoBytes(b, 4, model)
	b = appendProtoBytes(b, 5, nil)
	b = appendProtoBytes(b, 6, []byte("/workspace"))
	b = appendProtoUint(b, 9, 1)
	b = appendProtoUint(b, 10, 1)
	b = appendProtoBytes(b, 11, source)
	b = appendProtoBytes(b, 14, []byte(repo))
	b = appendProtoBytes(b, 22, []byte(agentID))
	b = appendProtoUint(b, 23, 8)
	b = appendProtoUint(b, 26, 1)
	b = appendProtoBytes(b, 31, []byte(branch))
	b = appendProtoBytes(b, 44, appendProtoBytes(nil, 1, kickoff))
	b = appendProtoBytes(b, 46, []byte(requestID))
	return appendProtoBytes(b, 49, []byte(messageID))
}

func grokRequestID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func appendProtoBytes(b []byte, field uint64, value []byte) []byte {
	b = binary.AppendUvarint(b, field<<3|2)
	b = binary.AppendUvarint(b, uint64(len(value)))
	return append(b, value...)
}

func appendProtoUint(b []byte, field, value uint64) []byte {
	b = binary.AppendUvarint(b, field<<3)
	return binary.AppendUvarint(b, value)
}

func protoBytesField(b []byte, field uint64) []byte {
	for len(b) != 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 || tag>>3 == 0 {
			return nil
		}
		b = b[n:]
		var size uint64
		switch tag & 7 {
		case 0:
			_, n = binary.Uvarint(b)
			if n <= 0 {
				return nil
			}
			size = uint64(n)
		case 1:
			size = 8
		case 2:
			size, n = binary.Uvarint(b)
			if n <= 0 || size > uint64(len(b)-n) {
				return nil
			}
			b = b[n:]
			if tag>>3 == field {
				return b[:size]
			}
		case 5:
			size = 4
		default:
			return nil
		}
		if size > uint64(len(b)) {
			return nil
		}
		b = b[size:]
	}
	return nil
}
