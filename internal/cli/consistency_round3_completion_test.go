package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func completionCLI(t *testing.T) *App {
	t.Helper()
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	if err := a.Store.Save(&session.Session{ID: "1207-155553", Name: "worker", Backend: "ssh", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestCompletionOffersAcceptedValues(t *testing.T) {
	a := completionCLI(t)
	for _, tc := range []struct {
		words, prefix string
		want          []string
	}{
		{"cp", "wo", []string{"worker:"}},
		{"cp -r ./out", "", []string{"1207-155553:", "worker:"}},
		{"cp worker:/tmp/a", "", nil},
		{"cp ./a worker:/tmp/a", "", nil},
		{"cp", "f.t", nil},
		{"exec --", "wo", nil},
		{"ssh --", "wo", nil},
		{"lock", "gaunt", nil},
		{"lock", "shell", nil},
		{"lock", "ben", []string{"bench"}},
		{"lock bench", "", nil},
		{"cache ls", "-", nil},
		{"system df", "-", nil},
		{"system prune-boot", "--y", []string{"--yes"}},
		{"archive save", "-", nil},
		{"system df", "-", nil},
		{"job wait", "-", nil},
		{"compose", "--non", nil},
		{"compose init", "--", []string{"--backend", "--file", "--host", "--non-interactive", "--profile", "--service"}},
		{"compose init", "--backend=ss", []string{"--backend=ssh"}},
		{"compose up", "--backend=ss", nil},
		{"compose up", "-", []string{"--detach", "--dry-run", "--file", "--parallel", "--template", "-d", "-f"}},
		{"compose ps", "-d", nil},
		{"compose ps", "--fo", nil},
		{"compose template", "", []string{"ls", "save"}},
		{"compose -f x.yaml template", "s", []string{"save"}},
		{"compose template save", "", nil},
		{"compose template save", "-", []string{"--dry-run", "--file", "-f"}},
		{"compose template ls", "-", nil},
		{"compose events", "--fo", []string{"--follow"}},
	} {
		got, err := a.completionCandidates(tc.prefix, strings.Fields(tc.words))
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s %s: %q, %v, want %q", tc.words, tc.prefix, got, err, tc.want)
		}
	}
}

// An unknown flag after the offered one makes every parser fail before the action runs.
func TestCompletionOffersAcceptedFlags(t *testing.T) {
	const bad = "--no-such-flag"
	a := completionCLI(t)
	a.Out, a.Err = &bytes.Buffer{}, &bytes.Buffer{}
	for _, c := range schemaCommands {
		i := slices.IndexFunc(c.Args, func(arg schemaArg) bool { return arg.Name == "ACTION" })
		if i == -1 || c.Name == "job" && runtime.GOOS == "windows" {
			continue
		}
		for _, action := range append([]string{""}, c.Args[i].Enum...) {
			words := append([]string{c.Name}, strings.Fields(action)...)
			offered, err := a.completionCandidates("-", words)
			if err != nil {
				t.Fatal(err)
			}
			for _, option := range offered {
				args := append(slices.Clone(words), option)
				j := slices.IndexFunc(c.Args, func(arg schemaArg) bool { return arg.Name == option || arg.Short == option })
				switch c.Args[j].Type {
				case "boolean":
				case "duration":
					args = append(args, "1m")
				case "path":
					args = append(args, "f.yaml")
				default:
					args = append(args, "2")
				}
				err := a.dispatch(t.Context(), append(args, bad))
				if !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), "unknown flag "+bad) {
					t.Errorf("%q is offered but refused: %v", args, err)
				}
			}
		}
	}
}

func TestBashCompletionScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil || runtime.GOOS != "linux" {
		t.Skip("needs bash 4 or later")
	}
	dir := t.TempDir()
	// The stub prints its query, then the candidate named by REPLY_WITH.
	stub := "#!/bin/sh\nprintf '%s|' \"$@\" >\"$QUERY\"\n[ -z \"$REPLY_WITH\" ] || echo \"$REPLY_WITH\"\n"
	if err := os.WriteFile(filepath.Join(dir, "sortie"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "web.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	const driver = `
compopt() { printf 'compopt %s\n' "$*"; }
eval "$SCRIPT"
complete -p sortie
COMP_WORDS=("$@") COMP_CWORD=$(($# - 1))
_sortie sortie "${COMP_WORDS[COMP_CWORD]}"
for word in "${COMPREPLY[@]}"; do echo "reply $word"; done
`
	for _, tc := range []struct {
		words, reply, query string
		want                []string
	}{
		{"cp f.t", "", ":f.t|cp|", nil},
		{"cp wo", "worker:", ":wo|cp|", []string{"compopt -o nospace", "reply worker:"}},
		{"cp we", "web:", ":we|cp|", []string{"compopt -o filenames", "reply web:", "reply web.txt"}},
		{"cp worker :", "worker:", ":worker:|cp|", nil},
		{"cp worker : /t", "", ":worker:/t|cp|", nil},
		{"run --host u @ h : 22 --backend = s", "ssh", ":s|run|--host|u@h:22|--backend|", []string{"reply ssh"}},
	} {
		query := filepath.Join(dir, "query")
		cmd := exec.CommandContext(t.Context(), bash, append([]string{"--norc", "-c", driver, "bash", "sortie"}, strings.Fields(tc.words)...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "SCRIPT="+completionScripts["bash"], "QUERY="+query, "REPLY_WITH="+tc.reply)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", tc.words, err, out)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if !strings.Contains(lines[0], "-o bashdefault -o default") {
			t.Errorf("no file fallback: %s", lines[0])
		}
		if !slices.Equal(lines[1:], tc.want) {
			t.Errorf("%s: %q, want %q", tc.words, lines[1:], tc.want)
		}
		got, err := os.ReadFile(query)
		if err != nil || string(got) != "completion|candidates|--|"+tc.query {
			t.Errorf("%s: query %q, %v, want %q", tc.words, got, err, tc.query)
		}
	}
}

func TestPowerShellCompletionScript(t *testing.T) {
	pwsh, err := exec.LookPath("pwsh")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("needs pwsh, and a shell script as the stub")
	}
	dir := t.TempDir()
	stub := "#!/bin/sh\nprintf '%s|' \"$@\" >\"$QUERY\"\n[ -z \"$REPLY_WITH\" ] || echo \"$REPLY_WITH\"\n"
	if err := os.WriteFile(filepath.Join(dir, "sortie"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "web.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	const driver = `Invoke-Expression $env:SCRIPT
[System.Management.Automation.CommandCompletion]::CompleteInput($env:LINE, $env:LINE.Length, $null).CompletionMatches | ForEach-Object { $_.CompletionText }`
	for _, tc := range []struct{ line, reply, query, want string }{
		{"sortie logs we", "web", ":we|logs|", "web"},
		{"sortie cp we", "web:", ":we|cp|", "web: ./web.txt"},
		{"sortie run ./we", "", ":./we|run|", "./web.txt"},
		{"sortie compose --file=we", "", ":--file=we|compose|", "--file=./web.txt"},
		{"sortie run --host u@h:22 be", "bench", ":be|run|--host|u@h:22|", "bench"},
	} {
		query := filepath.Join(dir, "query")
		cmd := exec.CommandContext(t.Context(), pwsh, "-NoProfile", "-NonInteractive", "-Command", driver)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "SCRIPT="+completionScripts["powershell"], "LINE="+tc.line, "QUERY="+query, "REPLY_WITH="+tc.reply)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", tc.line, err, out)
		}
		if got := strings.Join(strings.Fields(string(out)), " "); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.line, got, tc.want)
		}
		if got, err := os.ReadFile(query); err != nil || string(got) != "completion|candidates|--|"+tc.query {
			t.Errorf("%s: query %q, %v, want %q", tc.line, got, err, tc.query)
		}
	}
}
