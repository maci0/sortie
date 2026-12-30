# Shell completion

| Shell | Load in current session |
| --- | --- |
| Bash (≥4; macOS 3.2 → use Zsh/newer Bash) | `source <(sortie completion bash)` |
| Zsh | `autoload -Uz compinit && compinit && source <(sortie completion zsh)` |
| Fish | `sortie completion fish \| source` |
| PowerShell | `sortie completion powershell \| Out-String \| Invoke-Expression` |

Offline Tab completion (no probing/launching): local session IDs/names, saved contexts, binary commands/actions/options/profiles/backends.

Options complete before/after operands, except after operands of `run`, `ssh`, `exec`, `batch exec` (forwarded). After an action, only its own options complete.

Falls back to local filenames when no Sortie candidate (e.g. `sortie compose -f sor`, `sortie run ./f`, `sortie cp f.t`). `sortie cp`: files + `NAME:`/`ID:`; remote paths never complete (after `NAME:`, Bash/Fish offer local paths).

`sortie completion sessions|profiles|contexts|backends` prints one value/line.
