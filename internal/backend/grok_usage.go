package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

// grokUsageBase is the Cloud Agents usage API. Its bearer key is a user API key
// (CURSOR_API_KEY), not the grok CLI login used by rpc.
const grokUsageBase = "https://api.cursor.com/v1/agents/"

// UsageSourceAPI and UsageSourceConversation identify whether Usage counters
// came from the Cloud Agents usage API (exact) or GetBackgroundComposerConversation
// (lower-bound estimate without system prompt, tool list, or cache split).
const (
	UsageSourceAPI          = "api"
	UsageSourceConversation = "conversation"
)

// Test seams: tests point the request at a local server and set a fake key.
var (
	usageEndpoint = grokUsageBase
	usageKey      = func() (string, error) {
		key := textbound.TrimEnvToken(os.Getenv("CURSOR_API_KEY"))
		if key == "" {
			return "", errors.New("no CURSOR_API_KEY: create a user API key at https://grok.com/dashboard/api-keys and export CURSOR_API_KEY")
		}
		return key, nil
	}
)

type usageCounters struct {
	CacheReadTokens  uint64 `json:"cacheReadTokens"`
	CacheWriteTokens uint64 `json:"cacheWriteTokens"`
	InputTokens      uint64 `json:"inputTokens"`
	OutputTokens     uint64 `json:"outputTokens"`
	TotalTokens      uint64 `json:"totalTokens"`
}

func (c usageCounters) total() uint64 {
	if c.TotalTokens > 0 {
		return c.TotalTokens
	}
	return c.CacheReadTokens + c.CacheWriteTokens + c.InputTokens + c.OutputTokens
}

// Usage reads an agent's cumulative token, cache, and overhead counters.
// When CURSOR_API_KEY is set, it reads exact counters (and per-run launch vs
// follow-up overhead) from the Cloud Agents usage API. Without CURSOR_API_KEY,
// it falls back to estimating lower-bound step, launch, and follow-up tokens
// from GetBackgroundComposerConversation using the local Grok login.
func (grok) Usage(ctx context.Context, s *session.Session) (Usage, error) {
	if s.Agent == "" {
		return Usage{}, fmt.Errorf("agent usage: session %s has no Grok agent", s.ID)
	}
	key, keyErr := usageKey()
	if keyErr != nil {
		u, convErr := grokConversationUsage(ctx, s.Agent)
		if convErr == nil {
			return u, nil
		}
		return Usage{}, fmt.Errorf("%w (conversation fallback failed: %v)", keyErr, convErr)
	}
	var out Usage
	err := doHTTPRetry(ctx, httpRetrySpec{
		httpMethod: http.MethodGet,
		url:        usageEndpoint + neturl.PathEscape(s.Agent) + "/usage",
		token:      key,
		accept:     "application/json",
		statusErr: func(resp *http.Response) error {
			body, rerr := textbound.StatusSnippet(resp.Body)
			return &rpcStatusError{Method: "GetAgentUsage", Code: resp.StatusCode, Status: resp.Status, Body: body, Err: rerr}
		},
		decode: func(r io.Reader) error {
			var doc struct {
				TotalUsage usageCounters `json:"totalUsage"`
				Runs       []struct {
					usageCounters
					Usage *usageCounters `json:"usage"`
				} `json:"runs"`
			}
			if err := json.NewDecoder(r).Decode(&doc); err != nil {
				return err
			}
			t := doc.TotalUsage
			u := Usage{
				CacheReadTokens:  t.CacheReadTokens,
				CacheWriteTokens: t.CacheWriteTokens,
				InputTokens:      t.InputTokens,
				OutputTokens:     t.OutputTokens,
				TotalTokens:      t.total(),
				Source:           UsageSourceAPI,
			}
			if len(doc.Runs) > 0 {
				runTotal := func(i int) uint64 {
					if doc.Runs[i].Usage != nil {
						return doc.Runs[i].Usage.total()
					}
					return doc.Runs[i].total()
				}
				u.LaunchTokens = runTotal(0)
				if len(doc.Runs) > 1 {
					u.Followups = uint64(len(doc.Runs) - 1)
					for i := 1; i < len(doc.Runs); i++ {
						u.FollowupTokens += runTotal(i)
					}
				}
			}
			out = u
			return nil
		},
	})
	if err != nil {
		return Usage{}, err
	}
	return out, nil
}

type convUsageBubble struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Thinking struct {
		Text string `json:"text"`
	} `json:"thinking"`
	ToolResults []struct {
		ToolName string          `json:"toolName"`
		Args     string          `json:"args"`
		RawArgs  string          `json:"rawArgs"`
		Content  string          `json:"content"`
		Result   json.RawMessage `json:"result"`
		Error    json.RawMessage `json:"error"`
		ToolCall json.RawMessage `json:"toolCall"`
	} `json:"toolResults"`
}

func grokConversationUsage(ctx context.Context, agent string) (Usage, error) {
	var doc struct {
		Conversation []convUsageBubble `json:"conversation"`
	}
	if err := rpc(ctx, "GetBackgroundComposerConversation", map[string]string{"bcId": agent}, &doc); err != nil {
		return Usage{}, err
	}
	return usageFromConversation(doc.Conversation), nil
}

// usageFromConversation estimates lower-bound model steps, input/output tokens,
// and launch vs follow-up overhead from GetBackgroundComposerConversation bubbles.
// Mirrors docs/labs/grok-token-usage.md: each thinking block (or first AI output
// after a human prompt or tool result batch) starts a model step reading all prior
// conversation context. Excludes system prompt, tool schemas, and cache split.
func usageFromConversation(conv []convUsageBubble) Usage {
	u := Usage{Source: UsageSourceConversation}
	var ctxToks, pendingToolRes uint64
	humanTurns := 0
	needNewStep := true
	sawToolInStep := false

	addTurnTokens := func(n uint64) {
		if humanTurns <= 1 {
			u.LaunchTokens += n
		} else {
			u.FollowupTokens += n
		}
	}
	startStep := func() {
		ctxToks += pendingToolRes
		pendingToolRes = 0
		u.ModelSteps++
		u.InputTokens += ctxToks
		addTurnTokens(ctxToks)
		needNewStep = false
		sawToolInStep = false
	}

	for i := range conv {
		b := &conv[i]
		if b.Type == "MESSAGE_TYPE_HUMAN" {
			ctxToks += pendingToolRes + estimateTokens(b.Text)
			pendingToolRes = 0
			humanTurns++
			if humanTurns > 1 {
				u.Followups++
			}
			needNewStep = true
			sawToolInStep = false
			continue
		}
		if len(b.ToolResults) > 0 {
			if needNewStep {
				startStep()
			}
			outT := estimateTokens(b.Thinking.Text) + estimateTokens(b.Text)
			var resT uint64
			for j := range b.ToolResults {
				tr := &b.ToolResults[j]
				outT += estimateTokens(tr.ToolName)
				switch {
				case tr.RawArgs != "":
					outT += estimateTokens(tr.RawArgs)
				case tr.Args != "":
					outT += estimateTokens(tr.Args)
				case len(tr.ToolCall) > 0:
					outT += estimateJSONTokens(tr.ToolCall)
				}
				resT += estimateTokens(tr.Content) + estimateJSONTokens(tr.Result) + estimateJSONTokens(tr.Error)
			}
			u.OutputTokens += outT
			addTurnTokens(outT)
			ctxToks += outT
			pendingToolRes += resT
			sawToolInStep = true
			continue
		}
		thT := estimateTokens(b.Thinking.Text)
		txT := estimateTokens(b.Text)
		if thT > 0 && txT == 0 {
			startStep()
			u.OutputTokens += thT
			addTurnTokens(thT)
			ctxToks += thT
			continue
		}
		if thT == 0 && txT == 0 {
			continue
		}
		if needNewStep || sawToolInStep {
			startStep()
		}
		outT := thT + txT
		u.OutputTokens += outT
		addTurnTokens(outT)
		ctxToks += outT
	}
	u.TotalTokens = u.InputTokens + u.OutputTokens
	return u
}

func estimateJSONTokens(raw json.RawMessage) uint64 {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" || string(raw) == `""` {
		return 0
	}
	return estimateTokens(string(raw))
}

// estimateTokens approximates BPE (o200k_base / Grok-2) token counts without
// external tokenizer tables (~3 bytes/token calibrated against live Grok
// conversations mixing prose, shell scripts, and JSON tool results).
func estimateTokens(s string) uint64 {
	n := len(s)
	if n == 0 {
		return 0
	}
	return uint64((n + 2) / 3)
}
