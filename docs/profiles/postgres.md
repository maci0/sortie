# PostgreSQL

Req: matching `postgres` + `initdb` (`PATH`), non-root SSH user, `POSTGRES_PASSWORD` (private env). `127.0.0.1:5432`, TCP SCRAM auth.

```sh
sortie run --backend=ssh --host=dbuser@worker --env-file db.env -d --name db postgres
sortie port db 5432:5432
```

`psql -h 127.0.0.1 -p 5432 -U dbuser -d postgres` (initial role = worker user). No args. `POSTGRES_PORT` in the env file changes the remote port (update tunnel).

First launch inits `postgres-data/` in workdir (may be empty mount/symlink). Interrupted init (`postgres-data.initializing`) wipes & re-inits next start; restart reuses finished cluster. Change password: `\password` in `psql`. Keep default workdir for isolation; back up before `rm`.
