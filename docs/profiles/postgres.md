# PostgreSQL

Put matching `postgres` and `initdb` binaries on the worker's PATH and connect over SSH as an unprivileged user. Put `POSTGRES_PASSWORD` in a private env file. PostgreSQL listens on IPv4 loopback and uses SCRAM password authentication for TCP.

```sh
sortie run --backend=ssh --host=dbuser@worker --env-file db.env -d --name db postgres
sortie port db 5432:5432
```

In another terminal, run `psql -h 127.0.0.1 -p 5432 -U dbuser -d postgres` and enter the password when prompted. The initial database role matches the worker account name. No positional arguments. To change the remote port, set `POSTGRES_PORT` in the env file and update the tunnel.

The first launch initializes `postgres-data` under the profile working directory, which may be an empty mount point or a symlink to an empty directory. If a crash interrupts that, the next start clears the directory and initializes it again; `postgres-data.initializing` marks this state. Restart reuses a finished cluster. Change an existing password with PostgreSQL's `\password` command in `psql`. Keep the default directory for session isolation and back up the database before removing the session.
