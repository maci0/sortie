package cli

import (
	"errors"
	"flag"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// nameRules says what session.ValidName accepts.
const nameRules = "use 1-63 letters, digits, dots, underscores or dashes, starting with a letter, excluding bc-"

var (
	listSortKeys   = []string{"created", "name", "backend", "profile"}
	listFilterKeys = []string{"backend", "name", "profile", "label", "status"}
)

// orList joins choices as "a, b or c".
func orList(choices []string) string {
	last := len(choices) - 1
	if last < 1 {
		return strings.Join(choices, "")
	}
	return strings.Join(choices[:last], ", ") + " or " + choices[last]
}

func checkParallel(n int) error {
	if n < 1 || n > 32 {
		return usageErrf("--parallel expects 1-32")
	}
	return nil
}

func checkInterval(d time.Duration) error {
	if d <= 0 {
		return usageErrf("--interval expects a positive duration")
	}
	return nil
}

// previewChoice interprets --yes and --dry-run on actions that preview unless --yes is given.
// --dry-run wins over --yes, and an explicit --dry-run=false without --yes is refused.
func previewChoice(fs *flag.FlagSet, yes, dry bool) (apply bool, err error) {
	if dry {
		return false, nil
	}
	if yes {
		return true, nil
	}
	drySet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "dry-run" {
			drySet = true
		}
	})
	if drySet {
		return false, usageErrf("use --yes to apply")
	}
	return false, nil
}

// hintError adds a pointer to the command's help to a usage error.
type hintError struct {
	error
	hint string
}

// Error puts the hint in the parentheses that end the message, if any.
func (e hintError) Error() string {
	if msg, ok := strings.CutSuffix(e.error.Error(), ")"); ok {
		return msg + "; " + strings.TrimPrefix(e.hint, "(")
	}
	return e.error.Error() + " " + e.hint
}
func (e hintError) Unwrap() error { return e.error }

// withHelpHint points a usage error of cmd, which may include an action, to its help, unless it
// already names a command to run. run words its own errors, and joined errors print one line each.
func withHelpHint(cmd string, err error) error {
	name, _, _ := strings.Cut(cmd, " ")
	_, joined := err.(interface{ Unwrap() []error })
	if joined || cmd == "run" || !slices.Contains(commandNames, name) || !errors.As(err, new(usageError)) || strings.Contains(err.Error(), "sortie ") {
		return err
	}
	if cmd == "help" {
		return hintError{err, "(see sortie --help)"}
	}
	return hintError{err, "(see sortie " + cmd + " --help)"}
}

// didYouMean returns a suggestion clause when raw is within two edits of choices, without echoing raw.
func didYouMean(raw string, choices []string) string {
	if raw == "" {
		return ""
	}
	if near := closest(raw, choices); near != "" {
		return fmt.Sprintf("; did you mean %q?", near)
	}
	return ""
}

// badAction answers a missing or unknown action, or an option in the action's place.
func (a *App) badAction(cmd, actions string, args []string) error {
	if !takesNoFlags(cmd) { // else dispatch checked them, and args are operands
		if _, help, err := a.noFlags(cmd, args); help || err != nil {
			return err
		}
	}
	hint := ""
	if len(args) > 0 {
		if i := schemaIndex(cmd); i >= 0 {
			if j := slices.IndexFunc(schemaCommands[i].Args, func(arg schemaArg) bool { return arg.Name == "ACTION" }); j >= 0 {
				hint = didYouMean(args[0], schemaCommands[i].Args[j].Enum)
			}
		}
	}
	return usageErrf("expected %s %s%s", cmd, actions, hint)
}

// typedFlag spells the flag called name as in args.
func typedFlag(name string, args []string) string {
	for _, arg := range args {
		if arg, _, _ = strings.Cut(arg, "="); arg == "-"+name || arg == "--"+name {
			return arg
		}
	}
	if len(name) == 1 {
		return "-" + name
	}
	return "--" + name
}

// misplacedOption says where the option called name belongs when command, which may include an
// action, documents it for other actions only. Otherwise it returns "".
func misplacedOption(command, name string, args []string) string {
	cmd, action, _ := strings.Cut(command, " ")
	i := slices.IndexFunc(schemaCommands, func(c schemaCommand) bool { return c.Name == cmd })
	if i < 0 {
		return ""
	}
	declared := schemaCommands[i].Args
	option := slices.IndexFunc(declared, func(arg schemaArg) bool { return arg.Name == "--"+name || arg.Short == "-"+name })
	actions := slices.IndexFunc(declared, func(arg schemaArg) bool { return arg.Name == "ACTION" })
	if option < 0 || actions < 0 {
		return ""
	}
	owners := slices.DeleteFunc(slices.Clone(declared[actions].Enum), func(action string) bool {
		return !takesOption(cmd, action, declared[option].Name)
	})
	typed := typedFlag(name, args)
	switch {
	case action != "" && slices.Contains(owners, action):
		return ""
	case len(owners) == 0 || len(owners) > 2 && action == "":
		return ""
	case len(owners) > 2:
		return typed + " does not apply to " + command
	}
	msg := typed + " belongs to " + cmd + " " + orList(owners)
	if j := slices.IndexFunc(args, func(arg string) bool { return slices.Contains(owners, arg) }); j >= 0 {
		msg += "; put it after " + args[j]
	}
	return msg
}

// valueRule says what a typed flag accepts, or "" for a flag that words its own errors.
func valueRule(f *flag.Flag) string {
	if f == nil {
		return ""
	}
	if g, ok := f.Value.(flag.Getter); ok {
		switch g.Get().(type) {
		case bool:
			return "true or false"
		case int:
			return "a whole number"
		case float64:
			return "a number"
		case time.Duration:
			return "a duration; " + durationUnits
		}
	}
	return ""
}

// textWidth is the most columns a line of help takes.
const textWidth = 100

// wrapText breaks text at spaces into lines of at most textWidth columns, the later ones indented.
func wrapText(text string, indent int) string { return wrapTextAt(text, indent, indent, textWidth) }

// wholePhrase is text that wrapping keeps on one line: a command with the words that point to it, a session
// with its ID, a quoted name of two words, or a reading with its label and unit.
var wholePhrase = regexp.MustCompile(`(\(?see )?sortie ([a-z-]+ ){0,2}--help|\(see sortie [a-z -]+\)|[a-z]+: sortie [a-z]+ [\w.-]+|sortie [a-z-]+|gh auth login|\(session [\w-]+\)|"[^" ]+ [^" ]+"|(CPU|RAM|disk|RX|TX) \d\S*( [KMGTPEZ]?i?B\b)?`)

// keepTogether marks the spaces of s, at which wrapTextAt then does not break.
func keepTogether(s string) string { return strings.ReplaceAll(s, " ", "\x00") }

// wrapTextAt breaks text that starts at column start into lines of at most width columns.
func wrapTextAt(text string, start, indent, width int) string {
	var b strings.Builder
	col := start
	text = wholePhrase.ReplaceAllStringFunc(text, keepTogether)
	for i, word := range strings.Fields(text) {
		word = strings.ReplaceAll(word, "\x00", " ")
		n := utf8.RuneCountInString(word)
		switch {
		case i == 0:
		case col+1+n > width:
			b.WriteString("\n" + strings.Repeat(" ", indent))
			col = indent
		default:
			b.WriteByte(' ')
			col++
		}
		b.WriteString(word)
		col += n
	}
	return b.String()
}

// manifestDuration is a sortie.yaml duration, read by parseDuration.
type manifestDuration time.Duration

func (d *manifestDuration) UnmarshalYAML(n *yaml.Node) error {
	v, err := parseDuration(n.Value)
	if n.Kind != yaml.ScalarNode || err != nil {
		// A TypeError lets the decoder go on and report every bad line; see yamlDurationLines.
		return &yaml.TypeError{Errors: []string{"line " + strconv.Itoa(n.Line) + ": cannot unmarshal" + notDuration}}
	}
	*d = manifestDuration(v)
	return nil
}

const notDuration = " into time.Duration"
