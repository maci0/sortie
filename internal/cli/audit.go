package cli

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const (
	auditDay      = "2006-01-02" // one file per UTC day in <state>/audit
	auditSince    = 24 * time.Hour
	maxAuditLine  = 1 << 20
	maxAuditArgs  = 64
	maxAuditIDs   = 1000
	maxAuditValue = 200
	hiddenValue   = "[hidden]"
)

// auditEntry is one line of the audit log. A command that can change something writes a "start" and an
// "end", one that only reads just the "end", and every lifecycle action between them an "action". Each
// line names its command in full, so none depends on another.
type auditEntry struct {
	Time     string   `json:"time"`
	Kind     string   `json:"kind"`
	Run      string   `json:"run"`
	Started  string   `json:"started"`
	Command  string   `json:"command"`
	Args     []string `json:"args,omitempty"`
	ReadOnly bool     `json:"read_only,omitempty"`
	Actor    string   `json:"actor,omitempty"`
	Parent   string   `json:"parent,omitempty"`
	PID      int      `json:"pid"`
	Terminal bool     `json:"terminal,omitempty"`
	Dir      string   `json:"directory,omitempty"`
	Version  string   `json:"version,omitempty"`

	// action
	Session string `json:"session,omitempty"`
	Action  string `json:"action,omitempty"`
	Backend string `json:"backend,omitempty"`
	Profile string `json:"profile,omitempty"`

	// end; ExitCode also belongs to an action
	ExitCode   *int     `json:"exit_code,omitempty"`
	ErrorKind  string   `json:"error_kind,omitempty"`
	DurationMS *int64   `json:"duration_ms,omitempty"`
	Sessions   []string `json:"sessions,omitempty"`
}

// auditRun is the command this process logs. Its methods accept nil, which logs nothing.
type auditRun struct {
	base  auditEntry
	begun time.Time

	mu        sync.Mutex
	sessions  []string
	errorKind string
	warned    bool
}

// touch notes a session the command used.
func (r *auditRun) touch(id string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.sessions) < maxAuditIDs && !slices.Contains(r.sessions, id) {
		r.sessions = append(r.sessions, id)
	}
}

func (r *auditRun) failed(kind string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errorKind = kind
}

// auditCommand logs the command line args and returns what logs its end. Help, version, schema and
// completion do nothing worth a record.
func (a *App) auditCommand(args []string) (end func(code int)) {
	none := func(int) {}
	if session.StateDirErr() != nil {
		return none
	}
	args, err := (&App{}).parseGlobalFlags(args)
	if err != nil || len(args) == 0 {
		return none
	}
	i := schemaIndex(args[0])
	if i < 0 {
		if isFlagArg(args[0]) {
			return none
		}
		return a.startAudit("unknown", nil, true) // the word may be free-form text
	}
	c := schemaCommands[i]
	if slices.Contains([]string{"help", "version", "schema", "completion"}, c.Name) || slices.ContainsFunc(optionsOf(c.Name, args[1:]), isHelpToken) {
		return none
	}
	readOnly := c.Effects == "read_only" || c.Name == "ls" || c.Name == "status"
	return a.startAudit(c.Name, auditArgs(c, args[1:]), readOnly)
}

func (a *App) startAudit(command string, args []string, readOnly bool) (end func(code int)) {
	dir, _ := os.Getwd()
	start := a.now()
	r := &auditRun{begun: start, base: auditEntry{
		Run: rand.Text()[:16], Started: start.UTC().Format(time.RFC3339Nano), Command: command, Args: args, ReadOnly: readOnly,
		Actor: auditActor(), Parent: parentName(), PID: os.Getpid(), Terminal: term.IsTerminal(int(os.Stdin.Fd())),
		Dir: auditText(dir), Version: a.Version,
	}}
	a.audit = r
	if !readOnly {
		a.appendAudit(auditEntry{Kind: "start"})
	}
	return func(code int) {
		took := a.now().Sub(start).Milliseconds()
		r.mu.Lock()
		e := auditEntry{Kind: "end", ExitCode: &code, ErrorKind: r.errorKind, DurationMS: &took, Sessions: slices.Clone(r.sessions)}
		r.mu.Unlock()
		a.appendAudit(e)
	}
}

// auditAction logs what the current command did to s.
func (a *App) auditAction(s *session.Session, action string, code *int) {
	if a.audit == nil {
		return
	}
	a.audit.touch(s.ID)
	a.appendAudit(auditEntry{Kind: "action", Session: s.ID, Action: action, Backend: s.Backend, Profile: s.ProfileName(), ExitCode: code})
}

// appendAudit adds e, completed with the current command, to the file of the day. One O_APPEND write per
// line keeps the lines of parallel processes apart. A failure warns once and never fails the command.
func (a *App) appendAudit(e auditEntry) {
	r := a.audit
	if r == nil || a.Store.Dir == "" {
		return
	}
	t := a.now().UTC()
	b := r.base
	e.Time, e.Run, e.Started, e.Command, e.Args, e.ReadOnly = t.Format(time.RFC3339Nano), b.Run, b.Started, b.Command, b.Args, b.ReadOnly
	e.Actor, e.Parent, e.PID, e.Terminal, e.Dir, e.Version = b.Actor, b.Parent, b.PID, b.Terminal, b.Dir, b.Version
	line, err := json.Marshal(e)
	if err == nil {
		err = appendLine(filepath.Join(a.Store.Dir, "audit", t.Format(auditDay)+".jsonl"), append(line, '\n'))
	}
	if err == nil {
		return
	}
	r.mu.Lock()
	warned := r.warned
	r.warned = true
	r.mu.Unlock()
	if !warned {
		a.writeErrLocked("warning: could not write the audit log: " + textbound.SingleLine(textbound.RedactFSErr(err).Error()) + "\n")
	}
}

func appendLine(path string, line []byte) error {
	open := func() (*os.File, error) { return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600) }
	f, err := open()
	if errors.Is(err, os.ErrNotExist) {
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		f, err = open()
	}
	if err != nil {
		return err
	}
	_, err = f.Write(line)
	return errors.Join(err, f.Close())
}

// auditActor names who runs the command: SORTIE_ACTOR, else the Paseo agent, else the OS user. The
// environment is the caller's word, not proof.
func auditActor() string {
	if name := auditText(strings.TrimSpace(os.Getenv("SORTIE_ACTOR"))); name != "" {
		return name
	}
	if id := auditText(os.Getenv("PASEO_AGENT_ID")); id != "" {
		return "paseo:" + id
	}
	if u, err := user.Current(); err == nil {
		return auditText(u.Username)
	}
	return ""
}

// parentName is the name of the parent process, on Linux only.
func parentName() string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(os.Getppid()) + "/comm")
	if err != nil {
		return ""
	}
	return auditText(strings.TrimSpace(string(b)))
}

// auditText makes s one bounded line without the home directory.
func auditText(s string) string {
	s = textbound.SingleLine(textbound.RedactHome(s))
	if len(s) > maxAuditValue {
		s = strings.ToValidUTF8(s[:maxAuditValue], "") + "..."
	}
	return s
}

// auditValues says how the audit log treats the string arguments of every command, by schema name:
// "plain" is logged, "word" only without spaces and "=", "key" only up to its "=", "command" only as the
// first word and a count, and "hidden" not at all. A name missing here is hidden.
var auditValues = map[string]string{
	"ACTION": "plain", "DEST": "plain", "DIRECTORY": "plain", "FILE": "plain", "ID": "word", "ID_OR_FILE": "plain",
	"LOCAL": "plain", "LOCAL:REMOTE": "plain", "NAME": "plain", "PROFILE": "plain", "REMOTE": "plain", "SOURCE": "plain", "UUID": "plain",
	"ARGS": "hidden", "ARGUMENT": "plain", "COMMAND": "command", "QUERY": "hidden", "SHELL_OR_SOURCE": "plain",

	"--alloc": "plain", "--backend": "plain", "--by": "plain", "--cloud": "plain", "--download": "plain", "--env-file": "plain", "--file": "plain",
	"--filter": "plain", "--format": "plain", "--gauntlet-agent": "plain", "--gpu": "plain", "--host": "plain", "--image": "plain", "--label": "plain", "--log": "plain",
	"--name": "plain", "--profile": "plain", "--provider": "plain", "--publish": "plain", "--pull": "plain", "--rendezvous": "plain",
	"--restart": "plain", "--runpod-cloud": "plain", "--runpod-image": "plain", "--service": "plain", "--sort": "plain", "--tail": "plain",
	"--task": "plain", "--template": "plain", "--upload": "plain", "--workdir": "plain", "--workload": "plain",
	"--env": "key", "--provider-opt": "key", "--runpod-opt": "key",
	"--message": "hidden", "--setup": "hidden",
}

var (
	auditKey  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
	auditWord = regexp.MustCompile(`^[A-Za-z0-9._/+-]{1,64}$`)
)

func auditValue(arg schemaArg, value string) string {
	rule := auditValues[arg.Name]
	if !strings.HasPrefix(arg.Type, "string") && arg.Type != "path" { // a number, duration or boolean
		rule = "plain"
	}
	switch rule {
	case "plain":
		if strings.Contains(value, "://") { // may carry a password or a signed query
			return hiddenValue
		}
		return auditText(value)
	case "word":
		if !auditWord.MatchString(value) {
			return hiddenValue
		}
		return value
	case "key":
		key, _, set := strings.Cut(value, "=")
		if !auditKey.MatchString(key) {
			return hiddenValue
		}
		if set {
			key += "=" + hiddenValue
		}
		return key
	}
	return hiddenValue
}

// auditArgs is the command line args of c as the audit log keeps it. Whatever c's schema does not
// explain is hidden with everything after it.
func auditArgs(c schemaCommand, args []string) []string {
	var operands []schemaArg
	for _, arg := range c.Args {
		if !isFlagArg(arg.Name) {
			operands = append(operands, arg)
		}
	}
	out := []string{}
	more := func(rest []string) string { return fmt.Sprintf("[%d hidden]", len(rest)) }
	options := true
	for i := 0; i < len(args); i++ {
		if len(out) >= maxAuditArgs {
			return append(out, fmt.Sprintf("[%d more]", len(args)-i))
		}
		token := args[i]
		if options && token == "--" {
			options = false
			if out = append(out, token); c.Name == "exec" || c.Name == "ssh" { // the default session's command follows
				operands = operands[len(operands)-1:]
			}
			continue
		}
		if options && isFlagArg(token) {
			name, value, attached := strings.Cut(token, "=")
			j := slices.IndexFunc(c.Args, func(o schemaArg) bool {
				return isFlagArg(o.Name) && (o.Name == name || o.Short == name || o.Name == "-"+name)
			})
			if j < 0 && bundledBooleans(c, token) { // -it
				out = append(out, token)
				continue
			}
			if j < 0 {
				return append(out, more(args[i:]))
			}
			switch arg := c.Args[j]; {
			case attached:
				out = append(out, name+"="+auditValue(arg, value))
			case arg.Type == "boolean" || i+1 == len(args):
				out = append(out, name)
			default:
				i++
				out = append(out, name, auditValue(arg, args[i]))
			}
			continue
		}
		if len(operands) == 0 {
			return append(out, more(args[i:]))
		}
		arg := operands[0]
		if !strings.HasSuffix(arg.Type, "[]") {
			operands = operands[1:]
		}
		switch auditValues[arg.Name] {
		case "plain", "word":
			out = append(out, auditValue(arg, token))
		case "command":
			if !auditWord.MatchString(token) {
				return append(out, more(args[i:]))
			}
			if out = append(out, token); i+1 < len(args) {
				out = append(out, more(args[i+1:]))
			}
			return out
		default:
			return append(out, more(args[i:]))
		}
	}
	return out
}

func bundledBooleans(c schemaCommand, token string) bool {
	for _, letter := range token[1:] {
		if !slices.ContainsFunc(c.Args, func(o schemaArg) bool { return o.Type == "boolean" && o.Short == "-"+string(letter) }) {
			return false
		}
	}
	return true
}

// auditItem is one command with its actions, put together from its lines.
type auditItem struct {
	Run        string       `json:"run"`
	Started    string       `json:"started"`
	Command    string       `json:"command"`
	Args       []string     `json:"args"`
	ReadOnly   bool         `json:"read_only"`
	Actor      string       `json:"actor"`
	Parent     *string      `json:"parent"`
	PID        int          `json:"pid"`
	Terminal   bool         `json:"terminal"`
	Dir        string       `json:"directory"`
	Version    string       `json:"version"`
	ExitCode   *int         `json:"exit_code"`
	ErrorKind  *string      `json:"error_kind"`
	DurationMS *int64       `json:"duration_ms"`
	Sessions   []string     `json:"sessions"`
	Actions    []auditEvent `json:"actions"`
}

type auditEvent struct {
	Time     string `json:"time"`
	Session  string `json:"session"`
	Action   string `json:"action"`
	Backend  string `json:"backend"`
	Profile  string `json:"profile"`
	ExitCode *int   `json:"exit_code"`
}

func init() {
	nullable := func(f schemaField) schemaField { f.Nullable = true; return f }
	code := nullable(integer("exit_code"))
	fields := []schemaField{str("run"), str("started"), str("command"), stringsField("args"), boolean("read_only"), str("actor"), optStr("parent"),
		integer("pid"), boolean("terminal"), str("directory"), str("version"), code, optStr("error_kind"), nullable(integer("duration_ms")), stringsField("sessions"),
		{Name: "actions", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{
			str("time"), str("session"), str("action"), str("backend"), str("profile"), code}}}}
	groups := []schemaField{str("key"), integer("commands"), integer("failed"), integer("no_end"), integer("launched"), integer("removed"), integer("duration_ms")}
	addCommand((*App).auditLog, "audit [OPTIONS] [ID]",
		"List the sortie commands run on this computer, who ran them and how they ended, from the local audit log. With ID, list the commands that used that session and what they did to it. Commands that only read are left out unless --all is set. With --by, count commands, failures, launched and removed sessions and time instead. Times are UTC.",
		"audit --since 7d worker", "read_only",
		[]schemaArg{
			{Name: "--since", Type: "duration", Default: "24h", Description: "show commands active in the last DUR"},
			{Name: "--all", Short: "-a", Type: "boolean", Description: "include commands that only read, such as ls and logs"},
			{Name: "--failed", Type: "boolean", Description: "only commands with a nonzero exit code"},
			{Name: "--by", Type: "string", Value: "KEY", Enum: auditKeys, Description: "count per actor, command, session or day"},
			{Name: "ID", Type: "string", Description: "optional session ID or name; after removal, only the numeric ID"},
		},
		schemaField{Name: "items", Type: "array", Items: &schemaItems{Type: "object", Fields: fields}},
		schemaField{Name: "groups", Type: "array", Items: &schemaItems{Type: "object", Fields: groups}})
}

func (a *App) auditLog(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	since := durationFlag(fs, "since", auditSince, "lookback")
	all := fs.Bool("all", false, "include commands that only read")
	fs.BoolVar(all, "a", false, "short for --all")
	failed := fs.Bool("failed", false, "only failed commands")
	by := fs.String("by", "", "count per key")
	ids, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if *since <= 0 {
		return usageErrf("--since expects a positive duration")
	}
	if flagWasSet(fs, "by") && !slices.Contains(auditKeys, *by) {
		return usageErrf("--by expects %s%s", orList(auditKeys), didYouMean(*by, auditKeys))
	}
	if len(ids) > 1 {
		return usageErrf("audit takes at most one ID or name")
	}
	id := ""
	if len(ids) == 1 {
		if id, err = a.localID(ctx, ids[0]); err != nil {
			return err
		}
	}
	items, err := a.readAudit(ctx, a.now().Add(-*since))
	if err != nil {
		return err
	}
	items = slices.DeleteFunc(items, func(it *auditItem) bool {
		return it.ReadOnly && !*all || *failed && (it.ExitCode == nil || *it.ExitCode == 0) ||
			id != "" && !slices.Contains(it.Sessions, id) && !slices.Contains(it.Args, id) && !slices.Contains(it.Args, ids[0])
	})
	if id != "" {
		for _, it := range items {
			it.Actions = slices.DeleteFunc(it.Actions, func(e auditEvent) bool { return e.Session != id })
		}
	}
	groups := []*auditGroup{}
	if *by != "" {
		groups = groupAudit(items, *by, id)
	}
	if a.json {
		if items == nil || *by != "" {
			items = []*auditItem{}
		}
		return a.emit(map[string]any{"items": items, "groups": groups})
	}
	if len(items) == 0 {
		a.note("no matching commands in the last " + shortDuration(*since) + " (see sortie audit --help)")
		return nil
	}
	if *by != "" {
		return a.printAuditGroups(groups, *by)
	}
	t := table{head: []string{"STARTED", "ACTOR", "TOOK", "RESULT", "COMMAND"}, right: []int{2}, spare: []int{2, 1}}
	for _, it := range items {
		took, result := "", "no end recorded"
		if it.DurationMS != nil {
			took = shortDuration(time.Duration(*it.DurationMS) * time.Millisecond)
		}
		if it.ExitCode != nil {
			result = "ok"
			if *it.ExitCode != 0 {
				result = fmt.Sprintf("exit %d", *it.ExitCode)
				if it.ErrorKind != nil {
					result += " " + *it.ErrorKind
				}
			}
		}
		t.add(auditTime(it.Started), textbound.SingleLine(it.Actor), took, textbound.SingleLine(result), textbound.SingleLine(strings.Join(append([]string{it.Command}, it.Args...), " ")))
		if id == "" {
			continue
		}
		for _, e := range it.Actions {
			action := e.Action
			if e.ExitCode != nil {
				action += fmt.Sprintf(" exit=%d", *e.ExitCode)
			}
			t.add(auditTime(e.Time), "", "", "", "  "+textbound.SingleLine(action))
		}
	}
	return a.printTable(&t)
}

var auditKeys = []string{"actor", "command", "session", "day"}

// auditGroup counts the commands that share one key.
type auditGroup struct {
	Key        string `json:"key"`
	Commands   int    `json:"commands"`
	Failed     int    `json:"failed"`
	NoEnd      int    `json:"no_end"` // still running or killed
	Launched   int    `json:"launched"`
	Removed    int    `json:"removed"`
	DurationMS int64  `json:"duration_ms"`
}

// groupAudit counts items by key, most commands first, days in order. By session, a command counts once
// for each session it used, or only for id when set.
func groupAudit(items []*auditItem, by, id string) []*auditGroup {
	groups := []*auditGroup{}
	index := map[string]*auditGroup{}
	for _, it := range items {
		var keys []string
		switch by {
		case "actor":
			keys = []string{it.Actor}
		case "command":
			keys = []string{it.Command}
		case "day":
			day, _, _ := strings.Cut(auditTime(it.Started), "T")
			keys = []string{day}
		case "session":
			if keys = it.Sessions; id != "" {
				keys = []string{id}
			}
		}
		for _, key := range keys {
			g := index[key]
			if g == nil {
				g = &auditGroup{Key: key}
				index[key] = g
				groups = append(groups, g)
			}
			g.Commands++
			if it.ExitCode == nil {
				g.NoEnd++
			} else if *it.ExitCode != 0 {
				g.Failed++
			}
			if it.DurationMS != nil {
				g.DurationMS += *it.DurationMS
			}
			for _, e := range it.Actions {
				if by == "session" && e.Session != key {
					continue
				}
				switch e.Action {
				case "started":
					g.Launched++
				case "removed":
					g.Removed++
				}
			}
		}
	}
	slices.SortFunc(groups, func(x, y *auditGroup) int {
		if by == "day" {
			return cmp.Compare(x.Key, y.Key)
		}
		return cmp.Or(cmp.Compare(y.Commands, x.Commands), cmp.Compare(x.Key, y.Key))
	})
	return groups
}

func (a *App) printAuditGroups(groups []*auditGroup, by string) error {
	if len(groups) == 0 {
		a.note("none of the matching commands used a session")
		return nil
	}
	count := func(n int) string {
		if n == 0 {
			return ""
		}
		return groupDigits(uint64(n))
	}
	t := table{head: []string{strings.ToUpper(by), "COMMANDS", "FAILED", "NO END", "LAUNCHED", "REMOVED", "TIME"}, right: []int{1, 2, 3, 4, 5, 6}, optional: []int{3}}
	for _, g := range groups {
		t.add(textbound.SingleLine(g.Key), count(g.Commands), count(g.Failed), count(g.NoEnd), count(g.Launched), count(g.Removed), shortDuration(time.Duration(g.DurationMS)*time.Millisecond))
	}
	return a.printTable(&t)
}

func auditTime(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// shortDuration rounds d to what a listing needs: 340ms, 12s, 1h5m, 24h.
func shortDuration(d time.Duration) string {
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}
	s := d.Round(time.Second).String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// readAudit returns the commands with a line since cutoff, in the order they started. It skips damaged
// lines, such as one cut short by a full disk, with a warning.
func (a *App) readAudit(ctx context.Context, cutoff time.Time) ([]*auditItem, error) {
	dir := filepath.Join(a.Store.Dir, "audit")
	files, err := os.ReadDir(dir) // sorted by day
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	runs := map[string]*auditItem{}
	var items []*auditItem
	damaged := 0
	for _, file := range files {
		day, err := time.Parse(auditDay+".jsonl", file.Name())
		if err != nil || !day.AddDate(0, 0, 1).After(cutoff) {
			continue
		}
		f, err := textbound.OpenNoFollowRegular(filepath.Join(dir, file.Name()))
		if err != nil {
			return nil, err
		}
		lines := bufio.NewScanner(f)
		lines.Buffer(nil, maxAuditLine)
		for lines.Scan() && ctx.Err() == nil {
			if len(bytes.TrimSpace(lines.Bytes())) == 0 {
				continue
			}
			var e auditEntry
			t, ok := time.Time{}, json.Unmarshal(lines.Bytes(), &e) == nil && e.Run != ""
			if ok {
				t, err = time.Parse(time.RFC3339Nano, e.Time)
				ok = err == nil
			}
			if !ok {
				damaged++
				continue
			}
			if t.Before(cutoff) {
				continue
			}
			it := runs[e.Run]
			if it == nil {
				it = &auditItem{Run: e.Run, Started: e.Started, Command: e.Command, Args: append([]string{}, e.Args...), ReadOnly: e.ReadOnly, Actor: e.Actor,
					Parent: optional(e.Parent), PID: e.PID, Terminal: e.Terminal, Dir: e.Dir, Version: e.Version, Sessions: []string{}, Actions: []auditEvent{}}
				runs[e.Run] = it
				items = append(items, it)
			}
			switch e.Kind {
			case "action":
				it.Actions = append(it.Actions, auditEvent{e.Time, e.Session, e.Action, e.Backend, e.Profile, e.ExitCode})
				if !slices.Contains(it.Sessions, e.Session) {
					it.Sessions = append(it.Sessions, e.Session)
				}
			case "end":
				it.ExitCode, it.ErrorKind, it.DurationMS = e.ExitCode, optional(e.ErrorKind), e.DurationMS
				it.Sessions = append([]string{}, e.Sessions...)
			}
		}
		err = lines.Err()
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("audit log %s: %w", file.Name(), err)
		}
	}
	if damaged > 0 {
		a.writeErrLocked(fmt.Sprintf("warning: skipped %d damaged audit log line(s)\n", damaged))
	}
	started := func(it *auditItem) time.Time { t, _ := time.Parse(time.RFC3339Nano, it.Started); return t }
	slices.SortStableFunc(items, func(x, y *auditItem) int { return started(x).Compare(started(y)) })
	return items, ctx.Err()
}
