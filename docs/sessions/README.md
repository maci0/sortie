# Inspect and manage a session

```sh
sortie inspect worker
sortie -o json inspect worker
sortie inspect --format '{{.ID}} {{.Machine}} {{.Run}}' worker
sortie top worker
sortie diff worker
sortie rename worker renderer
```

Use a session ID or name. Without a target, `inspect`, `top`, `diff`, `health`, `snapshot` and `diagnose` use the current repository’s latest session. Outside a repository, they can select the sole saved session.

- `inspect` reads machine and workload state and inventory without resuming the agent. Use `-o json` for structured output or `--format` for a Go text template. Sortie appends a missing newline to nonempty results.
- `top` sorts a process snapshot by CPU use. It shows PID, user, CPU and memory percentages and command name without arguments. Where `ps` comes from BusyBox, it shows memory size, and CPU time where that `ps` has it, instead, unsorted.
- `diff` compares the Gauntlet working tree with the launch revision, including committed, staged and unstaged changes to tracked files only.
- `rename` assigns a unique local name without changing the session ID. Run `sortie inspect renderer` with the new name. JSON includes `id` and `name`.

## Inspect template fields

The template receives `.ID`, `.Name`, `.Labels`, `.Backend`, `.Repo`, `.Branch`, `.Profile`, `.Machine`, `.MachineError`, `.Run`, `.Resumed`, and `.Inventory`. Inventory fields are `.Inventory.OS`, `.Inventory.Arch`, `.Inventory.LogicalCPUs`, `.Inventory.MemoryTotalKiB`, and `.Inventory.DiskTotalKiB`. Use `if` or `with` for fields that may be unavailable.

```sh
sortie inspect --format '{{with .Inventory.LogicalCPUs}}{{.}}{{else}}unknown{{end}}' renderer
```

[Documentation](../README.md) · [Local storage and session recovery](local-state.md) · [Artifact archives](archive.md) · [Detached workload supervision](supervision.md)
