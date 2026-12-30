# Interactive shell

![sortie run shell selects a backend and opens an interactive shell over SSH.](../assets/diagrams/profiles-shell.svg)

```sh
sortie run shell
```

SSH shell on backend; no workload, run log, or exit marker. `-d` (`--detach`) provisions detached; `sortie ssh ID` reconnects, `sortie ssh ID hostname` runs one cmd.

Exit keeps session. Detached Grok: [keepalive](../backend/grok.md). Copy files before `sortie rm --force ID` (cloud).

## Detached access

```sh
sortie run --backend=ssh --host=user@buildbox -d --name desk shell
sortie exec desk -- uname -a
sortie ssh desk
sortie rm desk
```

`rm` leaves existing SSH hosts running. No args, env file, or `--image`. Use `sortie exec` (1 cmd), `sortie cp` (files), or [custom script](custom.md) (logs + exit status).
