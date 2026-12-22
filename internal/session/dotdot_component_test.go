package session

import (
	"slices"
	"strings"
	"testing"
)

// The component scan replaces splitting the path into a slice, which stays
// the reference it is compared against: setup.sh rm -rf's Workdir, so a ".."
// the scan misses is a broad removal.
func TestHasDotDotComponentMatchesSplitReference(t *testing.T) {
	t.Parallel()
	reference := func(path string) bool {
		return slices.Contains(strings.Split(path, "/"), "..")
	}
	for _, path := range []string{
		"", ".", "..", "...", "./..", "../..", "a/../b", "a/..", "a//..", "/..",
		"..a", "a..", "a/b", "a/.../b", ".../..", "~/.sortie/x/../y", ".. /x",
		"x/ .. /y", "/workspace", "~/.sortie/ab/r", "a/./b", "/../", "..\u2028/x",
	} {
		if got, want := hasDotDotComponent(path), reference(path); got != want {
			t.Errorf("hasDotDotComponent(%q) = %v, reference %v", path, got, want)
		}
	}
}
