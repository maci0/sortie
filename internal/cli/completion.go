package cli

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
)

var completionKinds = []string{"bash", "zsh", "fish", "powershell", "sessions", "profiles", "contexts", "backends", "candidates"}

func init() {
	addCommand((*App).completion, "completion SHELL | completion SOURCE | completion candidates -- :PREFIX [WORD...]",
		"Print a completion script for bash, zsh, fish or powershell, or list live local candidates. SOURCE is sessions, profiles, contexts or backends.", "completion zsh", "read_only", []schemaArg{
			{Name: "SHELL_OR_SOURCE", Type: "string", Required: true, Enum: completionKinds, Description: "shell, candidate source or completion query"},
			{Name: "QUERY", Type: "string[]", Description: "for candidates, pass -- followed by a colon-prefixed current word and the preceding words"},
		})
}

var errCompletionSource = usageError{"expected bash, zsh, fish or powershell, or a candidate source: sessions, profiles, contexts or backends (see sortie completion --help)"}

func (a *App) completion(_ context.Context, args []string) error {
	var choices []string
	var err error
	switch {
	case len(args) >= 3 && args[0] == "candidates" && args[1] == "--":
		prefix, ok := strings.CutPrefix(args[2], ":")
		if !ok {
			return usageErrf("completion prefix must begin with a colon")
		}
		choices, err = a.completionCandidates(prefix, args[3:])
	case len(args) == 1:
		if script, ok := completionScripts[args[0]]; ok {
			_, err := fmt.Fprintln(a.Out, script)
			return err
		}
		choices, err = a.completionSource(args[0])
	default:
		return errCompletionSource
	}
	if err != nil {
		return err
	}
	for _, choice := range choices {
		if _, err := fmt.Fprintln(a.Out, choice); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) completionSource(source string) ([]string, error) {
	switch source {
	case "profiles":
		return launchProfiles(), nil
	case "backends":
		names := backend.Names()
		if ok, _ := experimentalAgyEnabled(); !ok {
			names = slices.DeleteFunc(slices.Clone(names), func(b string) bool { return b == "agy" })
		}
		return names, nil
	case "contexts":
		path, err := configPath()
		if err != nil {
			return nil, err
		}
		cfg, _, err := loadSortieConfig(path)
		return slices.Sorted(maps.Keys(cfg.Contexts)), err
	case "sessions":
		if a.storeFromEnv {
			if err := session.StateDirErr(); err != nil {
				return nil, err
			}
		}
		all, err := a.readableSessions()
		if err != nil {
			return nil, err
		}
		var choices []string
		for _, s := range all {
			choices = append(choices, s.ID)
			if s.Name != "" {
				choices = append(choices, s.Name)
			}
		}
		return choices, nil
	default:
		if hint := didYouMean(source, completionKinds); hint != "" {
			return nil, usageErrf("expected bash, zsh, fish or powershell, or a candidate source: sessions, profiles, contexts or backends%s (see sortie completion --help)", hint)
		}
		return nil, errCompletionSource
	}
}

func (a *App) completionCandidates(prefix string, words []string) ([]string, error) {
	outputs := []string{outputAuto, outputText, outputJSON}
	for len(words) > 0 {
		name, _, inline := strings.Cut(words[0], "=")
		inline = inline || attachedOutput(name)
		if name != "-o" && name != "--output" && !attachedOutput(name) {
			break
		}
		words = words[1:]
		if !inline {
			if len(words) == 0 {
				return filterCandidates(outputs, "", prefix), nil
			}
			words = words[1:]
		}
	}
	if len(words) == 0 {
		if name, value, ok := strings.Cut(prefix, "="); ok && (name == "-o" || name == "--output") {
			return filterCandidates(outputs, name+"=", value), nil
		}
		if strings.HasPrefix(prefix, "-") {
			return filterCandidates([]string{"-h", "--help", "-o", "--output", "-v", "--version"}, "", prefix), nil
		}
		return filterCandidates(commandNames, "", prefix), nil
	}

	command := words[0]
	idx := schemaIndex(command)
	if idx == -1 {
		return nil, nil
	}
	args := schemaCommands[idx].Args
	flags := map[string]schemaArg{}
	for _, arg := range args {
		if strings.HasPrefix(arg.Name, "-") {
			flags[arg.Name] = arg
			if arg.Short != "" {
				flags[arg.Short] = arg
			}
		}
	}
	var positional []string
	var flag string
	used := map[string]bool{}
	parseOptions := true
	for _, word := range words[1:] {
		if flag != "" {
			flag = ""
			continue
		}
		if parseOptions && word == "--" {
			parseOptions = false
			continue
		}
		if parseOptions && isFlagArg(word) {
			name, value, inline := strings.Cut(word, "=")
			if _, ok := flags["-"+name]; ok && len(name) > 2 {
				name = "-" + name // -label
			}
			for !strings.HasPrefix(name, "--") && len(name) > 2 && flags[name[:2]].Type == "boolean" {
				used[flags[name[:2]].Name] = true
				name = "-" + name[2:] // -dp: the last letter may take a value
			}
			arg, ok := flags[name]
			if ok {
				if arg.Type != "boolean" && !inline {
					flag = arg.Name
				}
				used[arg.Name] = value != "false"
			}
			continue
		}
		positional = append(positional, word)
		parseOptions = parseOptions && !operandsEndOptions(command, positional)
	}

	if !parseOptions && len(positional) == 0 && (command == "ssh" || command == "exec") {
		return nil, nil // a command for the default session
	}
	lead := ""
	if parseOptions && flag == "" && strings.HasPrefix(prefix, "-") {
		name, value, inline := strings.Cut(prefix, "=")
		options := slices.DeleteFunc(slices.Collect(maps.Keys(flags)), func(option string) bool {
			return !takesOption(command, first(positional), flags[option].Name) || command == "compose" && slices.Equal(positional, []string{"template", "ls"})
		})
		if !inline {
			return filterCandidates(options, "", prefix), nil
		}
		if !slices.Contains(options, name) {
			return nil, nil
		}
		flag, lead, prefix = flags[name].Name, name+"=", value
	}
	if flag == "" && (used["--all"] || used["--scan"] || command == "config" && used["--file"]) {
		return nil, nil // the option replaces the operand
	}
	var source string
	var choices []string
	switch flag {
	case "--backend":
		source = "backends"
	case "--profile":
		source = "profiles"
	case "--template":
		if a.storeFromEnv {
			if err := session.StateDirErr(); err != nil {
				return nil, err
			}
		}
		choices = a.savedTemplates()
	case "--label":
		if command == "batch" {
			if a.storeFromEnv {
				if err := session.StateDirErr(); err != nil {
					return nil, err
				}
			}
			if all, err := a.readableSessions(); err == nil {
				for _, s := range all {
					choices = append(choices, s.Labels...)
				}
			}
		}
	case "--filter":
		if key, val, hasEq := strings.Cut(prefix, "="); hasEq {
			lead, prefix = lead+key+"=", val
			switch key {
			case "backend":
				choices = backend.Names()
			case "profile":
				choices = remote.Profiles()
			case "status":
				choices = backend.StatusNames()
			case "name", "label":
				if a.storeFromEnv {
					if err := session.StateDirErr(); err != nil {
						return nil, err
					}
				}
				if all, err := a.readableSessions(); err == nil {
					for _, s := range all {
						if key == "name" && s.Name != "" {
							choices = append(choices, s.Name)
						} else if key == "label" {
							choices = append(choices, s.Labels...)
						}
					}
				}
			}
		} else {
			for _, key := range listFilterKeys {
				choices = append(choices, key+"=")
			}
		}
	case "":
		source, choices = completionPosition(command, positional, args)
	default:
		choices = flags[flag].Enum
	}
	if source != "" {
		var err error
		choices, err = a.completionSource(source)
		if err != nil {
			return nil, err
		}
	}
	// cp takes one NAME:PATH, so a second is not offered.
	if command == "cp" && flag == "" && (len(positional) == 0 || len(positional) == 1 && !strings.Contains(positional[0], ":")) {
		sessions, err := a.completionSource("sessions")
		if err != nil {
			return nil, err
		}
		for _, id := range sessions {
			choices = append(choices, id+":")
		}
	}
	return filterCandidates(choices, lead, prefix), nil
}

// operandsEndOptions reports whether words after these operands belong to a profile or remote command.
func operandsEndOptions(command string, positional []string) bool {
	switch command {
	case "run", "ssh", "exec":
		return true
	case "batch":
		return positional[0] == "exec"
	}
	return false
}

// savedTemplates returns the valid saved Compose template names from the local store.
func (a *App) savedTemplates() []string {
	if a.Store.Dir == "" {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(a.Store.Dir, "templates"))
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if name, ok := strings.CutSuffix(entry.Name(), ".yaml"); ok && session.ValidName(name) && entry.Type().IsRegular() {
			names = append(names, name)
		}
	}
	return names
}

// takesOption reports whether command accepts option after action, which is empty before the action.
func takesOption(command, action, option string) bool {
	switch command {
	case "archive", "cache", "system":
		return action == "prune" || action == "prune-boot"
	case "job":
		return action == "logs"
	case "mux":
		return action == "start"
	case "service":
		return action == "run" || action == "install" && option != "--log"
	case "skill":
		return action == "install"
	case "agent":
		switch option {
		case "--limit":
			return action == "events" || action == "metrics"
		case "--force":
			return action == "stop"
		}
		return false
	case "config": // --file replaces the action
		return action == ""
	case "batch":
		if option == "--yes" {
			return action == "" || action == "rm"
		}
		return true
	case "compose":
		var options []string
		switch action {
		case "":
			options = []string{"--file", "--template", "--parallel", "--dry-run", "--yes", "--follow", "--detach"}
		case "init":
			options = []string{"--file", "--non-interactive", "--service", "--backend", "--profile", "--host"}
		case "watch":
			options = []string{"--file", "--template", "--interval", "--once"}
		case "rolling-update":
			options = []string{"--file", "--template", "--dry-run", "--yes"}
		case "template":
			options = []string{"--file", "--dry-run"}
		case "config":
			options = []string{"--file", "--template"}
		case "events":
			options = []string{"--file", "--template", "--follow"}
		case "up":
			options = []string{"--file", "--template", "--parallel", "--dry-run", "--detach"}
		case "ps", "logs", "wait":
			options = []string{"--file", "--template", "--parallel", "--dry-run"}
		default: // down, scale, restart
			options = []string{"--file", "--template", "--parallel", "--dry-run", "--yes"}
		}
		return slices.Contains(options, option)
	}
	return true
}

func completionPosition(command string, positional []string, args []schemaArg) (string, []string) {
	switch command {
	case "keepalive", "rm", "start", "stop", "restart", "resume", "pause", "git-login": // any number of IDs
		return "sessions", nil
	case "service":
		if len(positional) > 0 {
			if positional[0] == "install" || positional[0] == "run" {
				return "sessions", nil
			}
			return "", nil
		}
	case "archive", "session":
		if len(positional) == 1 {
			if positional[0] == "save" || positional[0] == "export" {
				return "sessions", nil
			}
			return "", nil
		}
	case "job": // its ID is a Nomad job, not a session
		if len(positional) > 0 {
			return "", nil
		}
	case "context":
		if len(positional) == 1 && (positional[0] == "use" || positional[0] == "show") {
			return "contexts", nil
		}
	case "compose":
		if len(positional) == 1 && positional[0] == "template" {
			return "", []string{"save", "ls"}
		}
	case "lock":
		if len(positional) == 0 {
			return "", slices.DeleteFunc(launchProfiles(), func(p string) bool {
				return p == remote.ProfileGauntlet || p == remote.ProfileShell
			})
		}
	case "help":
		switch len(positional) {
		case 0:
			return "", append(slices.Clone(commandNames), "backend", "profile", "rendezvous")
		case 1:
			if names := topicNames(positional[0]); names != nil {
				return "", names
			}
			if i := schemaIndex(positional[0]); i >= 0 {
				if j := slices.IndexFunc(schemaCommands[i].Args, func(arg schemaArg) bool { return arg.Name == "ACTION" }); j >= 0 {
					return "", schemaCommands[i].Args[j].Enum
				}
			}
		}
	case "schema":
		if len(positional) == 0 {
			return "", commandNames
		}
	}
	for _, arg := range args {
		if strings.HasPrefix(arg.Name, "-") {
			continue
		}
		if len(positional) > 0 {
			positional = positional[1:]
			continue
		}
		switch arg.Name {
		case "PROFILE":
			return "profiles", nil
		case "ID":
			return "sessions", nil
		default:
			return "", arg.Enum
		}
	}
	return "", nil
}

func filterCandidates(choices []string, lead, prefix string) []string {
	var filtered []string
	for _, choice := range choices {
		if strings.HasPrefix(choice, prefix) {
			filtered = append(filtered, lead+choice)
		}
	}
	slices.Sort(filtered)
	return slices.Compact(filtered)
}

var completionScripts = map[string]string{
	// Bash splits words at "=", ":" and "@". Options accept a separate value, so "=" is dropped;
	// ":" and "@" are joined to their neighbors again.
	"bash": `_sortie() {
 local cur="$2" word stem='' join=''
 local -a before=()
 for word in "${COMP_WORDS[@]:1:COMP_CWORD-1}"; do
   case $word in
     =) join=''; continue ;;
     [:@]) if (( ${#before[@]} )); then before[${#before[@]}-1]+=$word; join=1; continue; fi ;;
   esac
   if [[ $join ]]; then before[${#before[@]}-1]+=$word; else before+=("$word"); fi
   join=''
 done
 case $cur in
   =) cur='' ;;
   [:@]) if (( ${#before[@]} )); then before[${#before[@]}-1]+=$cur; join=1; cur=''; fi ;;
 esac
 if [[ $join ]]; then stem=${before[${#before[@]}-1]}; before=("${before[@]:0:${#before[@]}-1}"); fi
 COMPREPLY=()
 while IFS= read -r word; do
   word=${word#"$stem"}
   if [[ $word ]]; then COMPREPLY+=("$word"); fi
 done < <(command sortie completion candidates -- ":$stem$cur" "${before[@]}" 2>/dev/null)
 if [[ ${COMPREPLY[0]-} == *: ]]; then
   while IFS= read -r word; do COMPREPLY+=("$word"); done < <(compgen -f -- "$cur")
   if (( ${#COMPREPLY[@]} == 1 )); then compopt -o nospace; else compopt -o filenames; fi
 fi
}
complete -o bashdefault -o default -F _sortie sortie`,
	"zsh": `#compdef sortie
_sortie() {
 local -a candidates preceding
 local ret=1
 preceding=("${(@)words[2,CURRENT-1]}")
 candidates=(${(f)"$(command sortie completion candidates -- ":$PREFIX" "${preceding[@]}" 2>/dev/null)"})
 if [[ ${candidates[1]-} == *: ]]; then
   compadd -S '' -- "${candidates[@]}" && ret=0
 elif (( ${#candidates} )); then
   compadd -- "${candidates[@]}"
   return
 fi
 [[ $PREFIX == -*=* ]] && compset -P '*='
 _files && ret=0
 return ret
}
compdef _sortie sortie`,
	"fish": `function __sortie_complete
    set -l preceding (commandline -opc)
    set -l token (commandline -ct)
    set -l candidates (command sortie completion candidates -- ":$token" $preceding[2..-1] 2>/dev/null)
    if set -q candidates[1]
        printf '%s\n' $candidates
        string match -q '*:' -- $candidates[1]; or return
    end
    set -l lead (string match -r '^-[^=]*=' -- $token)
    for file in (__fish_complete_path (string replace -r '^-[^=]*=' '' -- $token))
        printf '%s\n' "$lead$file"
    end
end
complete -c sortie -f -a '(__sortie_complete)'`,
	"powershell": `Register-ArgumentCompleter -Native -CommandName sortie -ScriptBlock {
 param($wordToComplete, $commandAst, $cursorPosition)
 $start = $cursorPosition - $wordToComplete.Length
 $preceding = @($commandAst.CommandElements | Select-Object -Skip 1 | Where-Object {
   $_.Extent.EndOffset -le $start
 } | ForEach-Object {
   if ($_ -is [System.Management.Automation.Language.StringConstantExpressionAst]) { $_.Value } else { $_.Extent.Text }
 })
 $candidates = @(& sortie completion candidates '--' (':' + $wordToComplete) @preceding 2>$null)
 $candidates
 # PowerShell completes file names itself when this block returns nothing, except after "--option=".
 $lead = if ($wordToComplete -match '^-[^=]*=') { $Matches[0] } else { '' }
 if (($lead -and -not $candidates) -or ($candidates -and $candidates[0].EndsWith(':'))) {
   [System.Management.Automation.CompletionCompleters]::CompleteFilename($wordToComplete.Substring($lead.Length)) | ForEach-Object {
     [System.Management.Automation.CompletionResult]::new($lead + $_.CompletionText, $_.ListItemText, $_.ResultType, $_.ToolTip)
   }
 }
}`,
}
