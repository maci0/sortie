# Inspect and manage a session

```sh
sortie inspect worker
sortie -o json inspect worker
sortie inspect --format '{{.ID}} {{.Machine}} {{.Run}}' worker
sortie top worker
sortie diff worker
sortie rename worker renderer
```

Arg: ID/name. Omitted (`inspect`/`top`/`diff`/`health`/`snapshot`/`diagnose`): repo latest, else sole saved outside repo.

- `inspect`: machine/workload state + inventory, no agent resume; `-o json` or `--format` Go template (trailing `\n` if nonempty).
- `top`: CPU-sorted procs (PID, user, CPU%, mem%, cmd sans args); BusyBox `ps`: unsorted mem (+ CPU time if present).
- `diff`: Gauntlet tree vs launch rev (committed/staged/unstaged tracked files).
- `rename`: unique local name, same ID (`sortie inspect renderer`; JSON: `id`, `name`).

## Timeline

```sh
sortie timeline
sortie timeline --since 6h
sortie timeline worker
sortie -o json timeline --since 168h
```

```text
SESSION          TIMELINE                  LASTED  RESULT
20261211-100000  ──━━━━━━━━━━━━━━━──        1h30m  exited 3
20261211-103000        ───                  10m0s  failed
trainer                      ──━━━━━━━━━━    1h0m  open

        2 ready                ████
                   ▄▄▄▄▄▄▄▄▄▄▄▄████▄▄▄▄▄▄
                   ██████████████████████
            UTC  ╵10:00      ╵11:00   now

3 sessions, at most 2 ready at once, 1 failed to launch
```

`timeline`: local lifecycle records only, no machine contacted. Default: last 24h; w/ ID/name: whole session (numeric ID after removal).
- `─`: launching, or after workload exit/stop/pause; `━`: between.
- `READY`: launch start → machine connected. Graph + `max_ready` count sessions from then until their end.
- `RESULT`: `open` (not removed; machine may be gone), `exited N`, `removed` (no exit recorded), `failed` (launch), `timed out`, `unknown` (neither saved nor removed: end unrecorded).
- Narrow TTY drops profile, then `READY`; <24 columns left to draw in, redirected, or unset/dumb `TERM`: table w/ `START`. ASCII sans UTF-8 or on `TERM=linux`. `NO_COLOR` disables color.
- JSON: `items` (`id`, `name`, `backend`, `profile`, `start`, `ready`, `end`, `state`, `exit_code`), `max_ready`. `end` is `null` unless recorded.

## Inspect template fields

`.ID`, `.Name`, `.Labels`, `.Backend`, `.Repo`, `.Branch`, `.Profile`, `.Machine`, `.MachineError`, `.Run`, `.Resumed`, `.Inventory` (`.OS`, `.Arch`, `.LogicalCPUs`, `.MemoryTotalKiB`, `.DiskTotalKiB`). Guard optionals w/ `if`/`with`.

```sh
sortie inspect --format '{{with .Inventory.LogicalCPUs}}{{.}}{{else}}unknown{{end}}' renderer
```

[Documentation](../README.md) · [Local storage and session recovery](local-state.md) · [Artifact archives](archive.md) · [Detached workload supervision](supervision.md)
