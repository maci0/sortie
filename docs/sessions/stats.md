# Watch session resource usage

```sh
sortie stats --watch worker
sortie stats --watch --all
sortie stats --no-stream worker
sortie -o json stats --watch --all
```

Arg: ID/name (omitted sans `--all`: repo latest, else sole saved outside repo). SSH-samples Linux CPU%, mem, root FS, cumulative non-loopback net bytes. `--all` warns on unreadable records, samples rest.

## Dashboard

Compatible TTY: watch refreshes in place ~1/s (Ctrl-C restores screen); `--all` rechecks saved list each tick.
- Row/session: CPU, mem, disk, delta rate (`RX/S`, `TX/S`), counters (`RX`, `TX`); failed sample = `no data`.
- `CPU HISTORY`: 1 bar/sample, newest right. `RAM`/`DISK` meters: yellow ≥85%, red ≥95%.
- 1 session: CPU+mem charts replace `CPU HISTORY` at ≥13 lines; CPU chart at ≥9 lines (gap = failed sample).
- Starts empty, keeps last 300 samples. Narrow TTY drops in order: counters, meters, name w/ charts, traffic, `CPU HISTORY`, disk, mem. Meters/graphs need UTF-8, omitted on `TERM=linux`. `NO_COLOR` disables color.

## Redirected output

Redirected, unset/dumb `TERM`, or `-o json`: plain sample stream, no escapes (JSON: 1 obj/sample). `--no-stream`: 1 round (conflicts w/ `--watch`).
