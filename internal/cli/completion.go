package cli

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

var completionKinds = []string{"bash", "zsh", "fish", "powershell", "sessions", "profiles", "contexts", "backends", "candidates"}

func init() {
	addCommand((*App).completion, "completion SHELL | completion SOURCE | completion candidates -- :PREFIX [WORD...]",
		"Print a shell completion script or live local candidates.", "completion zsh", "read_only", []schemaArg{
			{Name: "SHELL_OR_SOURCE", Type: "string", Enum: completionKinds, Description: "shell, candidate source or completion query"},
			{Name: "QUERY", Type: "string[]", Description: "for candidates, pass -- followed by a colon-prefixed current word and the preceding words"},
		})
}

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
		return usageErrf("expected a shell or candidate source (see sortie completion --help)")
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
		return backend.Names(), nil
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
		all, err := a.Store.List()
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
		return nil, usageErrf("expected a shell or candidate source (see sortie completion --help)")
	}
}

func (a *App) completionCandidates(prefix string, words []string) ([]string, error) {
	for len(words) > 0 {
		name, _, inline := strings.Cut(words[0], "=")
		if name != "-o" && name != "--output" {
			break
		}
		words = words[1:]
		if !inline {
			if len(words) == 0 {
				return filterCandidates([]string{"auto", "text", "json"}, "", prefix), nil
			}
			words = words[1:]
		}
	}
	if len(words) == 0 {
		if name, value, ok := strings.Cut(prefix, "="); ok && (name == "-o" || name == "--output") {
			return filterCandidates([]string{"auto", "text", "json"}, name+"=", value), nil
		}
		return filterCandidates(commandNames, "", prefix), nil
	}

	command := words[0]
	idx := slices.IndexFunc(schemaCommands, func(c schemaCommand) bool { return c.Name == command })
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
		if parseOptions && strings.HasPrefix(word, "-") {
			name, _, inline := strings.Cut(word, "=")
			if arg, ok := flags[name]; ok && arg.Type != "boolean" && !inline {
				flag = arg.Name
			}
			continue
		}
		positional = append(positional, word)
		parseOptions = false
	}

	lead := ""
	if parseOptions && flag == "" && strings.HasPrefix(prefix, "-") {
		name, value, inline := strings.Cut(prefix, "=")
		if !inline {
			return filterCandidates(slices.Sorted(maps.Keys(flags)), "", prefix), nil
		}
		flag, lead, prefix = flags[name].Name, name+"=", value
		if flag == "" {
			return nil, nil
		}
	}
	var source string
	var choices []string
	switch flag {
	case "--backend":
		source = "backends"
	case "--profile":
		source = "profiles"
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
	return filterCandidates(choices, lead, prefix), nil
}

func completionPosition(command string, positional []string, args []schemaArg) (string, []string) {
	switch command {
	case "keepalive", "rm", "start", "stop", "restart", "resume": // any number of IDs
		return "sessions", nil
	case "context":
		if len(positional) == 1 && (positional[0] == "use" || positional[0] == "show") {
			return "contexts", nil
		}
	case "help":
		switch {
		case len(positional) == 0:
			return "", append(slices.Clone(commandNames), "backend", "profile", "rendezvous")
		case len(positional) == 1 && positional[0] == "backend":
			return "backends", nil
		case len(positional) == 1 && positional[0] == "profile":
			return "profiles", nil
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
	"bash": `_sortie() {
 local cur="$2" word
 local -a before=()
 for word in "${COMP_WORDS[@]:1:COMP_CWORD-1}"; do
   if [[ $word == = ]]; then continue; fi
   before+=("$word")
 done
 [[ $cur == = ]] && cur=''
 COMPREPLY=()
 while IFS= read -r word; do COMPREPLY+=("$word"); done < <(
   command sortie completion candidates -- ":$cur" "${before[@]}" 2>/dev/null
 )
}
complete -F _sortie sortie`,
	"zsh": `#compdef sortie
_sortie() {
 local -a candidates preceding
 preceding=("${(@)words[2,CURRENT-1]}")
 candidates=(${(f)"$(command sortie completion candidates -- ":$PREFIX" "${preceding[@]}" 2>/dev/null)"})
 (( ${#candidates} )) && compadd -- "${candidates[@]}"
}
compdef _sortie sortie`,
	"fish": `function __sortie_complete
    set -l preceding (commandline -opc)
    command sortie completion candidates -- ":$(commandline -ct)" $preceding[2..-1] 2>/dev/null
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
 & sortie completion candidates '--' (':' + $wordToComplete) @preceding 2>$null
}`,
}
