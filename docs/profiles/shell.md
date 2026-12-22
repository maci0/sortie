# Interactive shell

![sortie run shell selects a backend and opens an interactive shell over SSH.](../assets/diagrams/profiles-shell.svg)

```sh
sortie run shell
```

Sortie opens an SSH shell on the selected backend’s machine. It starts no background workload and creates no run log or exit marker. Use `-d` (`--detach`) to provision without attaching, then `sortie ssh ID` to reconnect or `sortie ssh ID hostname` to run one command.

Exiting the shell leaves the session available. For a detached Grok VM, use the [keepalive](../backend/grok.md). Copy out needed files before releasing a cloud shell with `sortie rm --force ID`.

## Detached access

```sh
sortie run --backend=ssh --host=user@buildbox -d --name desk shell
sortie exec desk -- uname -a
sortie ssh desk
sortie rm desk
```

This example uses an existing server, which removal leaves running. The shell profile takes no positional arguments, env file or container image. Use `sortie exec` for one command, `sortie cp` for files or a [custom script](custom.md) for a job with logs and an exit status.
