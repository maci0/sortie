package cli

import (
	"fmt"
)

// commandNames is every spelling dispatch accepts as a command token, aliases included; the
// unknown-command suggestion searches it.
var commandNames = []string{
	"attach", "logs", "ssh", "exec", "status", "wait", "pull", "ls", "list", "ps", "inspect", "rm", "prune", "run",
	"profiles", "doctor", "update", "upgrade", "version", "schema", "help",
}

// unknownCommandErr reports an unknown command token as a usage error.
func unknownCommandErr(name string) error { return usageError{unknownCommandMsg(name)} }

// unknownCommandMsg is the unknown-command line, plus a suggestion when a command is one or two
// typos away. The token itself is never echoed (it is user text: controls, escapes, personal
// data); only the command name is.
func unknownCommandMsg(name string) string {
	if s := commandSynonyms[name]; s != "" {
		return fmt.Sprintf("unknown command; use sortie %s (see sortie --help)", s)
	}
	if s := closest(name, commandNames); s != "" {
		return fmt.Sprintf("unknown command; did you mean %q? (see sortie --help)", s)
	}
	return "unknown command (see sortie --help)"
}

// commandSynonyms maps words other tools use to the sortie command for them.
var commandSynonyms = map[string]string{
	"kill": "stop", "remove": "rm", "delete": "rm", "destroy": "rm", "terminate": "rm",
	"create": "run", "launch": "run", "up": "run", "shell": "run shell", "connect": "ssh", "down": "compose down",
	"images": "profiles", "container": "ls",
}

// closest returns the choice one or two edits from name, nearest first and then in order, or "" when
// none is that close. Short choices (at most 4 runes) and prune need a single edit or adjacent swap.
func closest(name string, choices []string) string {
	// Beyond two edits, or with every character replaced, a suggestion would be a guess.
	rn := []rune(name)
	best, bestDist := "", min(3, len(rn))
	for _, cmd := range choices {
		rc := []rune(cmd)
		if len(rn) == len(rc) {
			for i := 0; i+1 < len(rc); i++ {
				if rn[i] == rc[i] {
					continue
				}
				if rn[i] == rc[i+1] && rn[i+1] == rc[i] && string(rn[i+2:]) == string(rc[i+2:]) {
					return cmd
				}
				break
			}
		}
		if d := editDistance(name, cmd, bestDist-1); d < bestDist && (d < 2 || len(rc) > 4 && cmd != "prune") {
			best, bestDist = cmd, d
		}
	}
	return best
}

// editDistance is the Levenshtein distance between a and b, abandoned as limit+1 once no row can
// come in under limit (row minima never decrease).
func editDistance(a, b string, limit int) int {
	ra, rb := []rune(a), []rune(b)
	if d := len(ra) - len(rb); d > limit || -d > limit {
		return limit + 1
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		row := cur[0]
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			row = min(row, cur[j])
		}
		if row > limit {
			return limit + 1
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}
