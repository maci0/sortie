# Redis

Foreground `redis-server` on `127.0.0.1:6379`, protected mode on. No password for loopback (trusted worker/client only).

```sh
sortie run --backend=ssh --host=worker -d --name cache redis
sortie port cache 6379:6379
```

`redis-cli -h 127.0.0.1 -p 6379 ping`. No args. `REDIS_PORT` in the env file changes the remote port (update tunnel). Default snapshot policy; data in `redis-data/` (keep default workdir for isolation; export before `rm`).
