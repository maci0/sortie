# code-server

Req: `code-server` (`PATH`), `PASSWORD` (private env). `127.0.0.1:8080`, password auth.

```sh
sortie run --backend=ssh --host=worker --env-file editor.env -d --name editor code-server
sortie port editor 8080:8080
```

Open `http://127.0.0.1:8080`. No args. `CODE_SERVER_PORT` in the env file changes the remote port (update tunnel). Opens workdir (`--workdir` before profile); settings: `code-server-data/`. Save before `rm`.
