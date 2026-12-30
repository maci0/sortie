# Geekbench CPU benchmark

![The CPU suite writes a session report; unlicensed runs publish to Geekbench Browser, while licensed runs keep results local.](../assets/diagrams/profiles-geekbench.svg)

Unlicensed publishes to Geekbench Browser. Licensed: `GEEKBENCH_LICENSE_EMAIL` + `GEEKBENCH_KEY` in private env (omit for public):

```sh
sortie run -d --keep --name cpu --env-file=geekbench.env geekbench
sortie wait cpu
sortie logs --follow=false cpu
```

Req: Linux x86_64, Python 3.9+. Bench script's Geekbench-only mode downloads/verifies pinned archive, runs CPU suite. Licensed unlocks + `--no-upload` (unlock briefly exposes license in worker `ps`).

`sortie logs ID`: JSON report (binary hash, result URL, licensed scores; unlicensed scores only on Geekbench Browser). Failures exit nonzero, drop scores. Geekbench 6.7.1 exceeds `vm.max_map_count=65530` → raises to `262144` via root/`sudo -n`, restores after (warns & continues without). Cleanup: `sortie rm cpu`. Local smoke: [bench](bench.md) w/ `GEEKBENCH` unset.
