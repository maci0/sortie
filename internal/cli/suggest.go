package cli

import (
	"fmt"
	"unicode/utf8"
)

// commandNames is every spelling dispatch accepts as a command token, aliases included; the
// unknown-command suggestion searches it.
var commandNames = []string{
	"attach", "logs", "ssh", "exec", "status", "wait", "pull", "ls", "list", "ps", "inspect", "rm", "prune", "run",
	"profiles", "doctor", "update", "version", "schema", "help",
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
	"kill": "stop", "remove": "rm", "delete": "rm", "destroy": "rm", "terminate": "rm", "pause": "stop",
	"create": "run", "launch": "run", "shell": "run shell", "connect": "ssh", "down": "compose down",
	"images": "profiles", "container": "ls", "sessions": "ls",
}

// closest returns the choice one or two edits from name, nearest first and then in order, or "" when
// none is that close. rm and prune delete, so they need a single edit.
func closest(name string, choices []string) string {
	// Beyond two edits, or with every character replaced, a suggestion would be a guess.
	best, bestDist := "", min(3, utf8.RuneCountInString(name))
	for _, cmd := range choices {
		if len(name) == len(cmd) {
			for i := 0; i+1 < len(cmd); i++ {
				if name[i] == cmd[i] {
					continue
				}
				if name[i] == cmd[i+1] && name[i+1] == cmd[i] && name[i+2:] == cmd[i+2:] {
					return cmd
				}
				break
			}
		}
		if d := editDistance(name, cmd, bestDist-1); d < bestDist && (d < 2 || cmd != "rm" && cmd != "prune") {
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
