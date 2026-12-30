# Ray

Single-worker Python + local Ray. Req (Linux): util-linux `unshare` (`--keep-caps`), `setpriv`, iproute2 `ip`, Python+Ray, unprivileged user/PID/net ns (loopback-only). Stage inputs/deps first.

```sh
sortie run --backend=ssh --host=worker --workdir=/srv/jobs -d --name ray-job ray task.py input.json
sortie logs --follow=false --tail 30 ray-job
sortie wait ray-job
```

Args: `<worker-.py> [args...]`. Call `ray.init()` in script; write to workdir/explicit path. Listeners stay in job ns.
