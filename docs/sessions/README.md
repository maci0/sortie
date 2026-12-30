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

## Inspect template fields

`.ID`, `.Name`, `.Labels`, `.Backend`, `.Repo`, `.Branch`, `.Profile`, `.Machine`, `.MachineError`, `.Run`, `.Resumed`, `.Inventory` (`.OS`, `.Arch`, `.LogicalCPUs`, `.MemoryTotalKiB`, `.DiskTotalKiB`). Guard optionals w/ `if`/`with`.

```sh
sortie inspect --format '{{with .Inventory.LogicalCPUs}}{{.}}{{else}}unknown{{end}}' renderer
```

[Documentation](../README.md) · [Local storage and session recovery](local-state.md) · [Artifact archives](archive.md) · [Detached workload supervision](supervision.md)
