# Copy over SSH

Use `sortie cp SOURCE DEST` with `ID:PATH` on one side; destination must be new (trailing `/` keeps source basename). Use `-r`/`--recursive` (before or after paths) for directories. Refuses links and special files. Non-resumable uploads preserve mtimes; other copies use current time.

## Resume a regular file

```sh
sortie cp --resume worker:/tmp/results.bin ./results.bin
sortie cp --resume ./dataset.bin worker:/tmp/dataset.bin
```

After an SSH error or Ctrl-C, rerun the same command. If the machine still holds a stalled upload, retrying terminates it after 15s of no data. Resume verifies the saved prefix against the source (restarting from byte 0 if different) and checks final length and SHA-256 before publishing. If the connection drops during publication and retry reports an existing destination, inspect that file before removing it.

Checkpoints are `.sortie-resume-*` beside the destination (uploads use a private checkpoint dir). Downloads save progress on SSH error or Ctrl-C; a forced kill can leave a local `.sortie-part-*` file and lose that attempt's progress. Success removes checkpoints; to abandon, delete checkpoints after stopping the copy.

Resume supports regular files only (not `-r`). Remote hosts need `sha256sum`/`shasum` and byte-counting `head`/`tail`; resumable uploads also need `flock`, GNU `stat`, and `mv -nT`.
