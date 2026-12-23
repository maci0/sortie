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

// maxGrokAgents is the page GrokSortieAgents asks for. ListBackgroundComposers ignored every offset
// field tried (pageOffset, offset, nextPageOffset), and n=500 returned a whole 203-agent account
// with no hasMore; a list that still reports hasMore fails rather than reads as complete.
const maxGrokAgents = 1000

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

type grokAgentList struct {
	Composers []struct {
		ID         string `json:"bcId"`
		Name       string `json:"name"`
		Status     string `json:"status"`
		IsArchived bool   `json:"isArchived"`
	} `json:"composers"`
	HasMore bool `json:"hasMore"`
}

func listGrokAgents(ctx context.Context) (grokAgentList, error) {
	var list grokAgentList
	err := rpc(ctx, "ListBackgroundComposers", map[string]int{"n": maxGrokAgents}, &list)
	return list, err
}

// GrokAgentStates reads the account snapshot. Older agents may be absent from the page.
func GrokAgentStates(ctx context.Context) (map[string]Status, error) {
	list, err := listGrokAgents(ctx)
	if err != nil {
		return nil, err
	}
	states := make(map[string]Status, len(list.Composers))
	for _, c := range list.Composers {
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
	if list.HasMore {
		return nil, fmt.Errorf("grok lists more than %d agents; the rest cannot be read", maxGrokAgents)
	}
	var candidates []GrokAgent
	for _, c := range list.Composers {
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
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(grokPromptReads, len(candidates)) {
		wg.Go(func() {
			for i := range jobs {
				conv, err := grokConversation(ctx, candidates[i].ID)
				if grokAgentMissing(err) { // deleted since the list was read
					continue
				}
				if err != nil {
					errs[i] = err
					continue
				}
				ours[i] = len(conv) > 0 && conv[0].Type == "MESSAGE_TYPE_HUMAN" && strings.Contains(conv[0].Text, promptMark)
			}
		})
	}
	for i := range candidates {
		jobs <- i
	}
	close(jobs)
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
