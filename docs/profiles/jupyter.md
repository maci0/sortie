# JupyterLab

Req: `jupyter-lab` (`PATH`), non-root user, `JUPYTER_TOKEN` (private env). `127.0.0.1:8888`, serves workdir.

```sh
sortie run --backend=ssh --host=worker --env-file notebook.env -d --name lab jupyter
sortie port lab 8888:8888
```

Open `http://127.0.0.1:8888/lab` w/ token. No args. `JUPYTER_PORT` in the env file changes the remote port (update tunnel). `--workdir` before profile serves existing dir. Save notebooks before `rm`.
