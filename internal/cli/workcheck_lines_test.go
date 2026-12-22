package cli

import (
	"strings"
	"testing"
)

// The cap counts commits, so the "<tree> uncommitted changes" marker must not
// fail a complete listing that reaches maxDrainCheckLines, which would refuse
// plain rm and record "unchecked:" instead of the SHAs. A listing past the cap
// still fails.
func TestWorkCheckLinesExcludesMarker(t *testing.T) {
	sha := strings.Repeat("a", 40)
	commit := sha + " subject"
	marker := sha + " uncommitted changes"
	clean := strings.Repeat(commit+"\n", maxDrainCheckLines-1) + commit
	for _, tc := range []struct {
		name    string
		out     string
		want    int
		overCap bool
	}{
		{"one commit", commit, 1, false},
		{"marker only", marker, 0, false},
		{"marker and commit", marker + "\n" + commit, 1, false},
		{"clean at cap", clean, maxDrainCheckLines, false},
		{"dirty at cap", marker + "\n" + clean, maxDrainCheckLines, false},
		{"dirty past cap", marker + "\n" + clean + "\n" + commit, maxDrainCheckLines + 1, true},
	} {
		got := workCheckLines(tc.out)
		if got != tc.want {
			t.Errorf("%s: workCheckLines = %d, want %d", tc.name, got, tc.want)
		}
		if over := got > maxDrainCheckLines; over != tc.overCap {
			t.Errorf("%s: over-cap = %v, want %v", tc.name, over, tc.overCap)
		}
	}
}
