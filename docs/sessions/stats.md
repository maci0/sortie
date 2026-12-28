# Watch session resource usage

```sh
sortie stats --watch worker
sortie stats --watch --all
sortie stats --no-stream worker
sortie -o json stats --watch --all
```

Use a saved session ID or name. With neither a target nor `--all`, Sortie
selects the current repository’s latest session or the sole saved session
outside a repository.

Sortie samples Linux CPU use, memory and root filesystem usage, and cumulative
network byte counters excluding loopback over SSH. `stats --all` names session
records it cannot read in a warning and samples the others.

## Dashboard

On a compatible terminal, watch mode refreshes a dashboard in place about once a
second. Press Ctrl-C to stop and return to the previous terminal screen. With
`--all`, each refresh checks the current list of saved sessions.

- One row per session shows CPU, memory and disk use, the traffic per second
  since the previous sample (`RX/S`, `TX/S`) and the machine's byte counters
  (`RX`, `TX`). A session whose sample failed shows `no data`.
- `CPU HISTORY` has one bar per sample, the newest at the right.
- The meters beside `RAM` and `DISK` turn yellow from 85% and red from 95%.
- With one session, charts of CPU and memory use take the place of
  `CPU HISTORY` if the terminal has at least 13 lines, and a chart of CPU use
  from 9 lines. A gap in a chart is a failed sample.

The dashboard starts without history and keeps the last 300 samples while it
runs. A narrow terminal leaves out the byte counters first, then the meters, the
name of a session with charts, the traffic, `CPU HISTORY`, disk and memory.
Meters and graphs need a UTF-8 locale and are left out on the Linux console
(`TERM=linux`). `NO_COLOR` turns the colors off.

## Redirected output

With redirected output, an unset or dumb `TERM`, or `-o json`, watch mode
streams ordinary samples without terminal escapes. JSON emits one object per
sample. Use `--no-stream` for one round of samples. It cannot be combined with
`--watch`.
