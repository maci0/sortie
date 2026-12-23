# Copy over SSH

Use `sortie cp SOURCE DEST` with `ID:PATH` on one side. The destination must be new. End a destination path with a slash to keep the source basename. Use `-r` or `--recursive`, before or after the paths, for a directory. Copy refuses links and special files. Uploads without `--resume` keep modification times. Other copies are dated when they are made.

## Resume a regular file

```sh
sortie cp --resume worker:/tmp/results.bin ./results.bin
sortie cp --resume ./dataset.bin worker:/tmp/dataset.bin
```

After an SSH error or Ctrl-C, repeat the same command. If the machine still holds an upload whose network dropped, the repeated command ends that upload once it has received nothing for 15 seconds. Resume checks the saved prefix against the source and starts from byte zero if they differ. It checks the completed file's length and SHA-256 before publishing it. If the connection drops during publication and a retry reports that the destination already exists, check that file before deciding whether to remove it.

Checkpoints are named `.sortie-resume-*` beside the destination. Uploads store their partial file in a private checkpoint directory. Downloads save their current progress when an interrupted SSH run returns control to the client. A forced process kill can leave a local `.sortie-part-*` file and lose progress from that attempt. Successful copies remove their checkpoint. To abandon a transfer, remove its checkpoint after the copy process has stopped.

Resume works with regular files and cannot be combined with `-r`. The remote host needs a SHA-256 tool (`sha256sum` or `shasum`) and byte-counting `head` and `tail`. Resumable uploads also require `flock`, GNU `stat`, and `mv -nT`.
