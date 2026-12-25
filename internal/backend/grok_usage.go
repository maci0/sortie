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
	"sync/atomic"

	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

// grokUsageBase is the Cloud Agents usage API. Its bearer key is a user API key
// (CURSOR_API_KEY), not the grok CLI login used by rpc.
const grokUsageBase = "https://api.cursor.com/v1/agents/"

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

// Usage reads an agent's cumulative token and cache counters. The request uses
// the same retry policy, Retry-After handling and same-host redirect guard as rpc.
func (grok) Usage(ctx context.Context, s *session.Session) (Usage, error) {
	if s.Agent == "" {
		return Usage{}, fmt.Errorf("agent usage: session %s has no Grok agent", s.ID)
	}
	key, err := usageKey()
	if err != nil {
		return Usage{}, err
	}
	var blocked atomic.Bool
	hc := rpcClient(&blocked)
	endpoint, base := usageEndpoint, rpcBackoffBase
	policy := retry.Network
	policy.Base = base
	policy.Sleep = rpcSleepFn()
	var out Usage
	err = retry.Do(ctx, policy, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+neturl.PathEscape(s.Agent)+"/usage", nil)
		if err != nil {
			return retry.Permanent(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Accept", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			if blocked.Load() {
				return retry.Permanent(err)
			}
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, rerr := textbound.StatusSnippet(resp.Body)
			err := &rpcStatusError{Method: "GetAgentUsage", Code: resp.StatusCode, Status: resp.Status, Body: body, Err: rerr}
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
				return retry.After(err, retry.ParseRetryAfter(resp.Header, rpcNowTime()))
			}
			return retry.Permanent(err)
		}
		var doc struct {
			TotalUsage struct {
				CacheReadTokens  uint64 `json:"cacheReadTokens"`
				CacheWriteTokens uint64 `json:"cacheWriteTokens"`
				InputTokens      uint64 `json:"inputTokens"`
				OutputTokens     uint64 `json:"outputTokens"`
				TotalTokens      uint64 `json:"totalTokens"`
			} `json:"totalUsage"`
		}
		derr := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&doc)
		textbound.DrainBody(resp.Body)
		if derr != nil {
			return derr
		}
		t := doc.TotalUsage
		u := Usage{
			CacheReadTokens: t.CacheReadTokens, CacheWriteTokens: t.CacheWriteTokens,
			InputTokens: t.InputTokens, OutputTokens: t.OutputTokens, TotalTokens: t.TotalTokens,
		}
		if u.TotalTokens == 0 {
			u.TotalTokens = u.CacheReadTokens + u.CacheWriteTokens + u.InputTokens + u.OutputTokens
		}
		out = u
		return nil
	})
	if err != nil {
		return Usage{}, err
	}
	return out, nil
}
