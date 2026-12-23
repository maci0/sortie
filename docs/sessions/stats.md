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
network byte counters excluding loopback over SSH. Watch mode refreshes an
in-place dashboard on a compatible terminal and marks failed samples as
unavailable. With `--all`, each refresh checks the current list of saved
sessions. Press Ctrl-C to stop and return to the previous terminal screen.
`stats --all` names session records it cannot read in a warning and samples the
others.

With redirected output, an unset or dumb `TERM`, or `-o json`, watch mode
streams ordinary samples without terminal escapes. JSON emits one object per
sample. Use `--no-stream` for one round of samples. It cannot be combined with
`--watch`.
