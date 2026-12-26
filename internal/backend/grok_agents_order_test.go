package backend

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// GrokSortieAgents reads prompts through a pool, so one read must be the one that finishes
// last: here the first candidate's, held until the other four are served. A result assembled in
// completion order would list it last; only list order may decide which agent is which.
func TestGrokSortieAgentsKeepsListOrderWhenPromptReadsFinishOutOfOrder(t *testing.T) {
	var mu sync.Mutex
	others, released := 0, make(chan struct{})
	calls := fakeGrokRPC(t, func(method, body string) string {
		if method == "ListBackgroundComposers" {
			return `{"composers":[
				{"bcId":"bc-1","name":"gauntlet o/r@main (20261209-100000)","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"},
				{"bcId":"bc-2","name":"gauntlet o/r@main (20261209-110000)","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"},
				{"bcId":"bc-3","name":"k0s VM o/r@main (20261209-120000)","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"},
				{"bcId":"bc-4","name":"shell VM o/r@main (20261209-130000)","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"},
				{"bcId":"bc-5","name":"bench VM o/r@main (20261209-140000)","status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}]}`
		}
		if strings.Contains(body, "bc-1") {
			select {
			case <-released:
			case <-time.After(5 * time.Second): // a single prompt worker would block here
			}
		} else {
			mu.Lock()
			others++
			done := others == 4
			mu.Unlock()
			if done {
				close(released)
			}
		}
		return `{"conversation":[{"type":"MESSAGE_TYPE_HUMAN","text":"I own this cloud workspace and want a VM ` + legacyPromptMark + `. Keep your turn open."}]}`
	})
	got, err := GrokSortieAgents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []GrokAgent{
		{"bc-1", "gauntlet o/r@main (20261209-100000)", Running, false},
		{"bc-2", "gauntlet o/r@main (20261209-110000)", Running, false},
		{"bc-3", "k0s VM o/r@main (20261209-120000)", Running, false},
		{"bc-4", "shell VM o/r@main (20261209-130000)", Running, false},
		{"bc-5", "bench VM o/r@main (20261209-140000)", Running, false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GrokSortieAgents = %+v\nwant %+v", got, want)
	}
	if len(*calls) != 6 {
		t.Fatalf("RPC calls %v; want the list and 5 prompt reads", *calls)
	}
}
