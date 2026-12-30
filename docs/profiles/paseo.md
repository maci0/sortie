# Paseo Bun

Native [maci0/paseo-bun CLI](https://github.com/maci0/paseo-bun/releases/latest) on Linux x86_64. Req: `curl`, `sha256sum`, `tar`. Each launch/restart resolves latest stable + SHA-256 from GitHub (failure aborts), verifies, caches by version+digest in `~/.sortie/paseo-bun`. Install agent tools separately.

```sh
sortie run -d --keep --name desk paseo
sortie logs desk --follow=false
sortie port desk 7676:6767
```

Keep tunnel open; run `paseo-bun --host 127.0.0.1:7676 ls`. Loopback access = shell access (trusted machine only). Relay disabled. Multi-instance/host: distinct `PASEO_PORT` per env (update tunnel).

No args. Unset `--workdir` for isolation. Daemon uses session-local `paseo-home` (kept on restart); save history pre-release. HTTP 503 via proxy: retry CLI with proxy vars unset.

## Check and restart

`sortie logs --follow=false --tail 30 desk`: resolved release + errors. `sortie restart desk`: re-resolves latest on reachable VM (reconnect CLI after). `--keep` retains cloud VM on exit; `sortie rm desk` removes session.
