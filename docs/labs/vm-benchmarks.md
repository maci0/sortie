# VM limits and benchmarks

2026-12-09, Antigravity CLI 1.5.25. Account-specific limits; image-dependent capacity.

|Backend|Concurrent|vCPU / RAM|Disk total / free at startup|
|---|---|---|---|
|Grok|31 SuperGrok (3+28 probes); 10 prior Premium|4 / 15.63 GiB|253.29 / 246.23 GiB ext4|
|Antigravity|15 prior (`RESOURCE_EXHAUSTED`); unretested|2 / 7.77 GiB|97.87 / 84.68 GiB overlay|
|SSH|Host-dep|Host-dep|`sortie ssh ID 'df -h "$HOME" .'`|

SuperGrok refused 32nd; removing 28 probes restored 3. Every running VM (incl. shell) uses 1 slot. Root, cwd, tmp share measured fs on cloud VMs.

Antigravity refused tailcat pre-SSH. Managed cmds worked via `agy --remote-agent`; **Overview > Terminal** = interactive shell. [Antigravity k0s](antigravity-kubernetes.md) · [Diagnostics](../provenance.md) · [Remote Agents](https://antigravity.google/docs/remote-agents/#interactive-terminal) · [Antigravity SSH](https://antigravity.google/docs/ssh/)

## Grok Ultra concurrency

2026-12-12: sync SSH checks verified **≥905 concurrent VMs** on 1 Ultra account (Grok later listed 1,000 running in 1 snapshot; true cap unknown). From 0 via Grok Build **Start from scratch** (no repo): 1,003 confirmed agents, 909 distinct tailcat addrs reached.

Shared check @ 11:13:42 UTC: 911 SSH endpoint assignments targeted → 910 guests scheduled → 907 matching timestamp pairs read (2 timestamps 5 s apart bracketing same interval) → **905** distinct VMs (both duplicate assignments subtracted regardless of result). Provisioning stalled ~1,000 w/o explicit refusal (new IDs absent after serial retry & archiving 1). Some answered SSH post-archive; archiving all 1,003 + deleting convs left 8/8 sampled unreachable.

### Earlier Ultra run

2026-12-11: 544 concurrent Grok agents (incl. 5 existing), 519 SSH-verified distinct tailcat addrs (detached shell, keepalive poll, batched lookups); stopped pre-refusal. Ultra publishes shared weekly model allowance, no VM cap. [Plans](https://docs.grok.com/build/agents-window/models-and-pricing#plans)

## Grok Linux VM capabilities

1 managed Grok VM, 2026-12-12 (Ubuntu 24.04.5 LTS, x86_64, kernel `6.12.115+`; images vary):

|Capability|Evidence|
|---|---|
|Root/init|`sudo -n id -u` = 0; PID 1 `tini` (no systemd init)|
|NS/cgroups|Root `unshare` user/net/mnt NS ok; cgroup v2 w/ CPU, cpuset, I/O, memory, hugetlb, PID|
|FUSE/overlay|SSH user R/W `/dev/fuse`; OverlayFS listed (mounts untested)|
|TUN/k8s|SSH user R/W `/dev/net/tun`; prior workers ran kernel Tailscale + k0s pods ([k0s trial](grok-tailscale-kubernetes.md))|
|Docker|No CLI on PATH in orig; fresh VM ran `hello-world` w/ Ubuntu Docker Engine 29.1.3 + OverlayFS via `dockerd` under `tini`; docs cite `fuse-overlayfs` + `iptables-legacy` for more complex setups ([Docker profile](../profiles/docker.md) · [Docs](https://docs.grok.com/build/agents-window/cloud-agent/setup#running-docker))|
|Desktop/GPU|X11 socket present (docs: remote desktop); no PCI display, `/dev/dri`, `/dev/nvidia*` ([Capabilities](https://docs.grok.com/build/agents-window/cloud-agent/capabilities#remote-desktop-control))|
|Nested virt|No `/dev/kvm`, `vmx`, `svm` (no KVM; no guarantee across profiles: [Setup](https://docs.grok.com/build/agents-window/cloud-agent/setup))|
|eBPF|Working as root (2027-01-02, kernel `6.12.120+`): JIT on (`bpf_jit_enable=1`, `harden=0`, `kallsyms=1`), BTF `/sys/kernel/btf/vmlinux` (5.3 MiB, 128,811 types), `bpffs` (`/sys/fs/bpf`), `tracefs`, `debugfs`, `lsm=capability,landlock,selinux,bpf` (`selinux` permissive), `unprivileged_bpf_disabled=2` (unpriv `bpf(2)` returns `EPERM`, root-reversible); absent: `CONFIG_SCHED_CLASS_EXT`, `CONFIG_NET_ACT_BPF`, `CONFIG_BPF_KPROBE_OVERRIDE`. Live root load+attach+run verified: `HASH`/`ARRAY`/`PERCPU_*`/`PROG_ARRAY`/`RINGBUF`/`SOCKMAP`/`DEVMAP`/`XSKMAP`/`LPM_TRIE` maps, `XDP` (`PROG_TEST_RUN` + `BPF_LINK_CREATE` on `lo`), `SOCKET_FILTER` (`SO_ATTACH_BPF` UDP), `KPROBE`, `TRACEPOINT`, `RAW_TRACEPOINT`, `TRACING` (`fentry` `do_nanosleep`), `LSM` (`bpf_lsm_task_getpgid`), `CGROUP_SKB`, `SYSCALL` (`BPF_F_SLEEPABLE`), `SCHED_CLS`/`SCHED_ACT`/`PERF_EVENT`/`CGROUP_SOCK`/`SOCK_OPS`/`SK_SKB`/`CGROUP_DEVICE`/`CGROUP_SOCK_ADDR`/`NETFILTER` load, and `bpffs` `OBJ_PIN`|
|Kernel modules|Blocked (2027-01-02, kernel `6.12.120+`): `/proc/config.gz` sets `CONFIG_MODULES=y` w/ 0 `=m` (1,499 `=y`), no `/lib/modules/` or `kmod`, empty `/proc/modules`, and cmdline `nomodule` latches `/proc/sys/kernel/modules_disabled=1`; root (`CapEff: 000001ffffffffff`) write `0` fails `EIO`, `init_module(2)`/`finit_module(2)` fail `EPERM` pre-ELF (so custom `.ko` cannot load)|
|Direct net|Loopback + link-local IPv6 only; prior workers reached UDP STUN, no internet IPv6 or direct worker UDP ([Net trial](grok-cni-performance.md))|

```sh
sortie ssh ID 'uname -rm; ls -l /dev/kvm; grep -m1 -Eo "\b(vmx|svm)\b" /proc/cpuinfo || true'
```

## Results

Arithmetic means, 3 fresh Linux x86_64 VMs/provider (1 sample/metric/VM; noise floor unmeasured): SHA-256 512 MiB/thread (all-vCPU: 4 Grok vs 2 Antigravity); memcpy 64 MiB×64; disk 256 MiB tmp, 1 MiB direct I/O+sync, 4,096 seeded QD1 rand reads; HTTPS connect+TLS+pinned 20,873,516 B GitHub binary (non-200/wrong size errors; fetch, not link bw). Predates `bench` reporting of CPU model, Python/SHA-256 impl (`_hashlib`/`_sha256`), curl/TLS/HTTP versions, load avgs, busy/stolen CPU-s; rerun before attributing to hardware (G = Grok, A = Antigravity).

|Metric|G1|G2|G3|G mean|A1|A2|A3|A mean|
|---|---:|---:|---:|---:|---:|---:|---:|---:|
|SHA-256 1T (MiB/s)|1748.32|1835.77|1835.29|1806.46|313.01|299.39|311.65|308.02|
|SHA-256 all (MiB/s)|6280.87|6923.97|6228.77|6477.87|617.19|570.02|606.30|597.84|
|Memcpy (MiB/s)|14558.35|16176.75|15660.10|15465.07|4478.88|4556.43|4435.31|4490.21|
|Seq direct W+sync (MiB/s)|1429.17|1486.40|1334.46|1416.68|292.14|331.52|308.36|310.67|
|Seq direct R (MiB/s)|1828.54|2246.77|1930.43|2001.91|678.96|719.58|727.88|708.81|
|4K rand R QD1 (IOPS)|51402.12|87644.46|51220.21|63422.26|1448.32|1485.38|1520.89|1484.86|
|4K rand R mean (µs/op)|19.45|11.41|19.52|16.79|690.46|673.23|657.51|673.73|
|HTTPS (B/s)|67454034|80863102|89772385|79363174|40369308|37544455|49768286|42560683|
|HTTPS TTFB (s)|0.229101|0.184104|0.152714|0.188640|0.355172|0.338126|0.253540|0.315613|
|HTTPS total (s)|0.309448|0.258134|0.232516|0.266699|0.517064|0.555968|0.419414|0.497482|

## Reproduce

`bench` profile runs the same workloads and sizes and ends with 1 JSON line: `workload` (resolved sizes), `script_sha256`, `started_utc`, `skipped`, `errors` (partial metrics dropped), `https_bytes` (20,873,516), `~`-collapsed paths (no login user):

```sh
sortie run -d bench
sortie logs      # follow until the JSON line, then Ctrl-C
sortie rm        # keeps the log as logs/ID.log in the state dir
```

`--env-file`: `BENCH_SCALE=small` (tiny, incomparable; `scale`+`workload` record it), `BENCH_SKIP_NET=1` (skips HTTPS, listed in `skipped`), `GEEKBENCH=6` (adds Geekbench 6 CPU: `geekbench.binary_sha256`, `geekbench.cpu_window_s` busy/stolen CPU-s; non-0 keeps error, no score). On Antigravity (refuses SSH), run `python3 -u internal/remote/profile_bench.py` in managed terminal. Private net: [k0s on Grok VMs](grok-tailscale-kubernetes.md).
