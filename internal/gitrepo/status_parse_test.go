package gitrepo

import (
	"strconv"
	"strings"
	"testing"
)

// statusFull is the every-line reference parseStatusListing must equal: it walks the whole
// listing, so the early return after the first path entry (the large-tree speed-up) is
// checked against the unoptimized read.
func statusFull(listing string) (status, error) {
	var st status
	for line := range strings.SplitSeq(listing, "\n") {
		switch {
		case line == "" || line[0] == '#':
			key, val, _ := strings.Cut(strings.TrimPrefix(line, "# branch."), " ")
			switch key {
			case "head":
				st.branch = val
			case "upstream":
				st.upstream = val
			case "ab":
				ahead, _, _ := strings.Cut(strings.TrimPrefix(val, "+"), " ")
				n, err := strconv.Atoi(ahead)
				if err != nil {
					return status{}, err
				}
				st.ahead = n
				st.upstreamRef = true
			}
		default:
			st.dirty = true
		}
	}
	return st, nil
}

// The listing is read to its first path entry once the branch and upstream headers are in,
// so every listing must parse to what the every-line reference reads: dirty flag, ahead
// count and branch survive, a listing whose headers follow an entry is still walked, and an
// unreadable count is refused on both paths.
func TestParseStatusListingMatchesFullWalk(t *testing.T) {
	t.Parallel()
	entries := "\n1 .M N... 100644 100644 100644 abcdef abcdef f.txt\n? untracked.txt"
	var huge strings.Builder
	for range 5000 {
		huge.WriteString("\n1 .M N... 100644 100644 100644 abcdef abcdef f.txt")
	}
	cases := map[string]string{
		"clean":           "# branch.oid 1111\n# branch.head main\n# branch.upstream origin/main\n# branch.ab +0 -0\n",
		"dirty":           "# branch.oid 1111\n# branch.head main\n# branch.upstream origin/main\n# branch.ab +2 -1" + entries,
		"huge dirty tree": "# branch.oid 1111\n# branch.head main\n# branch.upstream origin/main\n# branch.ab +2 -1" + huge.String(),
		"entry first":     "1 .M N... 100644 100644 100644 abcdef abcdef f.txt\n# branch.head main\n# branch.ab +3 -0" + entries,
		"no upstream":     "# branch.oid 1111\n# branch.head main" + entries,
		"detached head":   "# branch.oid 1111\n# branch.head (detached)" + entries,
		"ahead only":      "# branch.oid 1111\n# branch.head main\n# branch.ab +7 -0" + entries,
		"behind only":     "# branch.oid 1111\n# branch.head main\n# branch.ab +0 -9" + entries,
		"no headers":      entries,
		"empty":           "",
	}
	for name, listing := range cases {
		got, gotErr := parseStatusListing(listing)
		want, wantErr := statusFull(listing)
		if (gotErr != nil) != (wantErr != nil) {
			t.Errorf("%s: err = %v, want %v", name, gotErr, wantErr)
			continue
		}
		if got != want {
			t.Errorf("%s: status = %+v, want %+v", name, got, want)
		}
	}
	if st, err := parseStatusListing("# branch.head main\n# branch.ab +x -0\n1 .M f"); err == nil || st != (status{}) {
		t.Errorf("unreadable ahead count = %+v, %v; want a refusal", st, err)
	}
}
