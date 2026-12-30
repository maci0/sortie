# Playwright

Req: `playwright` (`PATH`), browsers, sys deps, matching client version. `127.0.0.1:3000`, unauth browser control (trusted worker/client only).

```sh
sortie run --backend=ssh --host=worker -d --name browser playwright
sortie port browser 3000:3000
```

WS URL: `sortie logs --follow=false --tail 30 browser`; pass to `chromium.connect()` w/ local tunnel port (keep path). Browsers run on worker. No args. `PLAYWRIGHT_PORT` in the env file changes the remote port (update tunnel).
