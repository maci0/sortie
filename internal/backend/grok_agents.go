package backend

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/maci0/sortie/internal/session"
)

const (
	// grokAgentPage is how many agents one ListBackgroundComposers call asks for. 626 take about 670 KB.
	grokAgentPage = 1000
	// maxGrokPages bounds a list whose server never ends it.
	maxGrokPages = 50
)

// grokPromptReads caps concurrent prompt reads in GrokSortieAgents: each
// candidate agent costs one conversation RPC, and reading them sequentially
// makes the caller wait for the sum of their round trips.
const grokPromptReads = 4

var (
	grokAgentID = regexp.MustCompile(`^bc-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// sortieAgentName matches nameAgent's titles. rvm-gauntlet 0.12 titled its gauntlet runs the
	// same way, so a match is confirmed by promptMark in the agent's prompt.
	sortieAgentName = regexp.MustCompile(`^(gauntlet|[a-z0-9-]+ VM) [^ @]+@[^ ]+ \(([0-9]{8}|[0-9]{4})-[0-9]{6}\)$`)
)

// ValidGrokAgentID reports whether id has the shape of a Grok agent ID (bc-UUID).
func ValidGrokAgentID(id string) bool { return grokAgentID.MatchString(id) }

// GrokAgent is an unarchived Grok agent that can hold a VM until archived: running, finished, failed,
// paused, or in a state sortie does not recognize (Unknown), which Release refuses to archive.
type GrokAgent struct {
	ID, Name string
	Status   Status
	Paused   bool // Status is Stopped, yet the agent still needs an archive
}

type listedGrokAgent struct {
	ID         string `json:"bcId"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	IsArchived bool   `json:"isArchived"`
}

// errMoreGrokAgents marks a list that Grok says goes on, without a way to read the rest.
var errMoreGrokAgents = errors.New("the rest cannot be read")

// listGrokAgents reads every page of the account's agents, newest first. With errMoreGrokAgents it returns
// the agents read so far.
func listGrokAgents(ctx context.Context) ([]listedGrokAgent, error) {
	var agents []listedGrokAgent
	seen := map[string]bool{} // an agent that moves to the top meanwhile shifts the pages
	request := map[string]any{"n": grokAgentPage, "usePageTokens": true}
	for range maxGrokPages {
		var page struct {
			Composers     []listedGrokAgent `json:"composers"`
			HasMore       bool              `json:"hasMore"`
			NextPageToken string            `json:"nextPageToken"`
		}
		if err := rpc(ctx, "ListBackgroundComposers", request, &page); err != nil {
			return nil, err
		}
		for _, c := range page.Composers {
			if !seen[c.ID] {
				seen[c.ID] = true
				agents = append(agents, c)
			}
		}
		if !page.HasMore {
			return agents, nil
		}
		if page.NextPageToken == "" || page.NextPageToken == request["pageToken"] {
			break
		}
		request["pageToken"] = page.NextPageToken
	}
	return agents, fmt.Errorf("grok lists more than %d agents; %w", len(agents), errMoreGrokAgents)
}

// GrokAgentStates reads the status of the account's agents. If Grok does not list them all, the oldest are
// absent.
func GrokAgentStates(ctx context.Context) (map[string]Status, error) {
	list, err := listGrokAgents(ctx)
	if err != nil && !errors.Is(err, errMoreGrokAgents) {
		return nil, err
	}
	states := make(map[string]Status, len(list))
	for _, c := range list {
		states[c.ID], _, _ = grokStatusOf(c.ID, c.Status, c.IsArchived)
	}
	return states, nil
}

// GrokSortieAgents lists the account's GrokAgents that sortie launched, newest first: titled by
// nameAgent and prompted with promptMark. An agent lost before nameAgent ran keeps Grok's own
// title and is not listed; its prompt releases the VM when no machine connects.
func GrokSortieAgents(ctx context.Context) ([]GrokAgent, error) {
	list, err := listGrokAgents(ctx)
	if err != nil {
		return nil, err
	}
	var candidates []GrokAgent
	for _, c := range list {
		st, paused, _ := grokStatusOf(c.ID, c.Status, c.IsArchived) // an unrecognized status is Unknown, listed
		if c.IsArchived || st == Stopped && !paused || !sortieAgentName.MatchString(c.Name) {
			continue
		}
		candidates = append(candidates, GrokAgent{ID: c.ID, Name: c.Name, Status: st, Paused: paused})
	}
	// Read prompts through grokPromptReads workers, keeping candidate order:
	// the title alone does not show who launched the agent (rvm-gauntlet
	// titled its runs the same way).
	ours := make([]bool, len(candidates))
	errs := make([]error, len(candidates))
	slots := make(chan struct{}, max(1, min(grokPromptReads, len(candidates))))
	var wg sync.WaitGroup
	for i := range candidates {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			conv, err := grokConversation(ctx, candidates[i].ID)
			if grokAgentMissing(err) { // deleted since the list was read
				return
			}
			if err != nil {
				errs[i] = err
				return
			}
			ours[i] = len(conv) > 0 && conv[0].Type == "MESSAGE_TYPE_HUMAN" && isSortiePrompt(conv[0].Text)
		})
	}
	wg.Wait()
	var agents []GrokAgent
	for i, ag := range candidates {
		if errs[i] != nil { // the first in list order, as a sequential read would report
			return nil, fmt.Errorf("read the prompt of agent %s: %w", ag.ID, errs[i])
		}
		if ours[i] {
			agents = append(agents, ag)
		}
	}
	return agents, nil
}

// isSortiePrompt matches both current prompts (which never mention sortie) and pre-0.39 prompts.
func isSortiePrompt(text string) bool {
	return strings.Contains(text, legacyPromptMark) ||
		strings.Contains(text, "/tmp/tc.log") ||
		strings.Contains(text, "tailcat serve")
}

func ambiguousGrokMutation(ctx context.Context, err error) bool {
	status, ok := errors.AsType[*rpcStatusError](err)
	return err != nil && ctx.Err() == nil && (!ok || status.Code >= 500)
}

func grokAgentMissing(err error) bool {
	status, ok := errors.AsType[*rpcStatusError](err)
	return ok && status.Code == http.StatusNotFound && strings.Contains(status.Body, "Background composer not found.")
}

// DeleteGrokAgent releases the VM before deleting its conversation.
func DeleteGrokAgent(ctx context.Context, id string) error {
	s := &session.Session{Agent: id}
	err := (grok{}).Release(ctx, s)
	if grokAgentMissing(err) {
		return nil
	}
	status, ok := errors.AsType[*rpcStatusError](err)
	expired := ok && status.Method == "GetBackgroundComposerInfo" && status.Code == http.StatusBadRequest && strings.Contains(status.Body, "Cloud Agent has expired")
	if err != nil && !expired {
		return err
	}
	err = rpc(ctx, "DeleteBackgroundComposer", map[string]string{"bcId": id}, nil)
	if err == nil || grokAgentMissing(err) {
		return nil
	}
	// A lost response can hide a successful delete. Read the agent again without replaying the POST.
	if ambiguousGrokMutation(ctx, err) {
		probe, cancel := context.WithTimeout(ctx, rpcTimeout)
		defer cancel()
		if _, probeErr := readGrokComposer(probe, s); grokAgentMissing(probeErr) {
			return nil
		}
	}
	return err
}
