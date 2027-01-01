# Audit log

Sortie logs every command on this computer, whoever runs it: a person, a script, an agent or a service.

```sh
sortie audit                        # commands of the last 24 hours that can change something
sortie audit --since 7d worker      # what used this session, and what was done to it
sortie audit --failed               # only commands with a nonzero exit code
sortie -o json audit --all --since 30d
```

`--all` adds commands that only read, such as `ls`, `status` and `logs`. After a session is removed, use its numeric ID.

## What is logged

`<state>/audit/YYYY-MM-DD.jsonl` holds one JSON object per line, one file per UTC day. `<state>` is `$XDG_STATE_HOME/sortie`, by default `~/.local/state/sortie`.

| `kind` | Written | Adds |
|---|---|---|
| `start` | before a command that can change something | |
| `action` | when a command launches, starts, stops, resumes, pauses, wakes or removes a session, or sees it end | `session`, `action`, `backend`, `profile`, `exit_code` |
| `end` | after every command | `exit_code`, `error_kind`, `duration_ms`, `sessions` |

Every line also has `time`, `run` (the same for all lines of one command), `started`, `command`, `args`, `actor`, `pid`, `directory` and `version`, and where they apply `parent` (name of the parent process, Linux only), `terminal` and `read_only`. A `start` without an `end` is a command that still runs or was killed.

`actor` is `SORTIE_ACTOR` if set, else `paseo:ID` inside a Paseo agent, else the OS user. Scripts and services can set `SORTIE_ACTOR` to name themselves.

The background process of a supervised run logs as `monitor`. Regular wakes by `sortie keepalive` and `sortie service` are not logged one by one. Help, `version`, `schema` and shell completion are not logged, nor are commands before the version that added the log; [`sortie history`](journal.md) has older lifecycle events.

## What is left out

- Values of `--env`, `--provider-opt` and `--runpod-opt` (their names are kept), `--message` and `--setup`.
- Profile arguments, and of a remote command everything after its first word.
- Any value with a URL, and everything from an option Sortie does not know.
- Error messages. Only their kind is kept.

These show as `[hidden]` or `[N hidden]`. Names, labels, paths, hosts and images are kept, so do not put secrets in them.

## Limits

- The log is not proof. Anyone who can write to the account's files can change it, and `actor` is what the caller says.
- Another computer's commands are not in it.
- If the log cannot be written, Sortie warns and the command goes on.
- A power failure can lose the newest lines. `sortie audit` skips damaged lines with a warning.
- Sortie never deletes it. `sortie system df` shows its size; delete old day files by hand.
