package session

import (
	"strings"
	"testing"
	"time"
)

// TestSaveRejectsOversized checks writes enforce Load's cap: a record over
// maxSessionFileBytes (Args is the only unbounded field) must fail at Save,
// never ack a file Load then rejects as corrupt.
func TestSaveRejectsOversized(t *testing.T) {
	t.Parallel()
	st := Store{Dir: t.TempDir()}
	args := make([]string, 4000)
	for i := range args {
		args[i] = strings.Repeat("x", 300)
	}
	s := &Session{ID: NewID(time.Now()), Backend: "ssh", Repo: "o/a", Dir: "/r/a", Args: args, Created: time.Now()}
	if err := st.Save(s); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("Save(oversized) err = %v, want exceeds %d bytes", err, maxSessionFileBytes)
	}
	if err := st.SaveNew(s); err == nil {
		t.Errorf("SaveNew(oversized) succeeded, want error")
	}
	if st.Exists(s.ID) {
		t.Errorf("oversized Save left a session file behind")
	}
	// A normal record still saves and loads.
	ok := &Session{ID: NewID(time.Now().Add(time.Second)), Backend: "ssh", Repo: "o/a", Dir: "/r/a", Args: []string{"--fast"}, Created: time.Now()}
	if err := st.Save(ok); err != nil {
		t.Fatalf("Save(normal): %v", err)
	}
	if _, err := st.Load(ok.ID); err != nil {
		t.Fatalf("Load(normal): %v", err)
	}
}
