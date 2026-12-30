# VM benchmarks

![The worker times CPU, memory, disk, and HTTPS tests, logs metrics and errors as JSON, and serves the log over SSH.](../assets/diagrams/profiles-bench.svg)

```sh
BENCH_SCALE=small BENCH_SKIP_NET=1 sortie run -d --keep --name smoke -e BENCH_SCALE -e BENCH_SKIP_NET bench
sortie wait smoke
sortie logs --follow=false --tail 1 smoke
```

Req: Linux x86_64, Python 3.9+, `curl`. Times CPU hashing, memory copy, disk I/O, HTTPS download; logs progress + final JSON over SSH. `sortie wait ID` exits nonzero if any step fails (populates `errors`); `sortie logs ID` (`--follow=false` for full failure log).

Env: `BENCH_SCALE=full` (default) | `small` (launch smoke); `BENCH_SKIP_NET=1` (skip HTTPS); `GEEKBENCH=6` (adds [Geekbench CPU + upload policy](geekbench.md)). [Sizes/results](../labs/vm-benchmarks.md)

Full: `sortie run -d --keep bench`. Compare identical scales only; verify `errors` empty; cleanup: `sortie rm smoke`.
