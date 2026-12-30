# Copy over SSH

`sortie cp SOURCE DEST` (`ID:PATH` one side); new dest (trailing `/` keeps basename); `-r`/`--recursive` (any pos) for dirs. Refuses links/special files. Non-resumable uploads keep mtime; else current time.

## Resume a regular file

```sh
sortie cp --resume worker:/tmp/results.bin ./results.bin
sortie cp --resume ./dataset.bin worker:/tmp/dataset.bin
```

- Rerun after SSH error/Ctrl-C; stalled remote upload killed on retry after 15s idle.
- Verifies saved prefix (else restarts byte 0) + final len/SHA-256 pre-publish. Drop mid-publish -> existing dest on retry: inspect before delete.
- Checkpoints: `.sortie-resume-*` beside dest (uploads: private dir), removed on success (stop copy before manual delete). Downloads save on SSH error/Ctrl-C; SIGKILL may leave `.sortie-part-*` and lose attempt progress.
- Regular files only (no `-r`). Remote needs `sha256sum`/`shasum`, byte `head`/`tail`; uploads also need `flock`, GNU `stat`, `mv -nT`.
