# VM limits and benchmarks

Measured 2026-12-09 with Antigravity CLI 1.5.25. Observed limits are account-specific. Capacity can vary by image.

| Backend | Concurrent environments | vCPU / RAM | Disk total / free at startup |
| --- | --- | --- | --- |
| Grok | 31 SuperGrok (3 existing + 28 probes); 10 on earlier Premium | 4 / 15.63 GiB | 253.29 / 246.23 GiB ext4 |
| Antigravity | 15 in an earlier test (`RESOURCE_EXHAUSTED`); cap not retested | 2 / 7.77 GiB | 97.87 / 84.68 GiB overlay |
| SSH | Host-dependent | Host-dependent | `sortie ssh ID 'df -h "$HOME" .'` |

On SuperGrok, Grok refused the next launch. Removing the 28 probes restored the original 3. Each running VM, including a shell session, uses one slot. On each cloud VM, the root, working directory, and temporary directory share the measured filesystem.

Antigravity's agent refused tailcat before SSH could connect. Managed commands worked through `agy --remote-agent`; **Overview > Terminal** gives an interactive shell. [Antigravity Kubernetes trial](antigravity-kubernetes.md) · [Launch diagnostics](../provenance.md) · [Remote Agents](https://antigravity.google/docs/remote-agents/#interactive-terminal) · [Antigravity SSH](https://antigravity.google/docs/ssh/).

## Grok Ultra concurrency

On 2026-12-12, synchronized SSH checks verified **≥905 concurrent VMs** on one Ultra account (Grok later listed 1,000 running agents in one snapshot; true cap unknown). Started from 0 using Grok Build **Start from scratch** (no repo): 1,003 confirmed agents, 909 distinct SSH tailcat addresses reached.

| Shared check starting at 11:13:42 UTC | Count |
| --- | ---: |
| SSH endpoint assignments targeted | 911 |
| Guests scheduled to write timestamps | 910 |
| Matching timestamp pairs read over SSH | 907 |
| Distinct concurrent VMs after subtracting both repeated assignments | **905** |

Guests wrote two timestamps 5 s apart bracketing the same interval (both possible duplicates excluded regardless of result). Provisioning stalled near 1,000 running agents with no explicit refusal (new IDs absent even after serial retry and archiving one agent). Some guests still answered SSH after archival; archiving all 1,003 and deleting conversations left 8/8 sampled endpoints unreachable.

### Earlier Ultra run

2026-12-11: reached 544 concurrent Grok agents (including 5 existing), 519 SSH-verified distinct tailcat addresses (detached shell, keepalive polling, batched lookups); stopped before refusal. Grok publishes Ultra's shared weekly model allowance without a VM cap. [Grok Build plans](https://docs.grok.com/build/agents-window/models-and-pricing#plans)

## Grok Linux VM capabilities

Live observations are from one managed Grok VM on 2026-12-12 (Ubuntu 24.04.5 LTS, x86_64, kernel `6.12.115+`). Other images can differ.

| Capability | Evidence |
| --- | --- |
| Root and init | `sudo -n id -u` returned 0. PID 1 was `tini`, so systemd was unavailable as init in this session. |
| Namespaces and cgroups | Root created transient user, network and mount namespaces with `unshare`. Cgroup v2 was mounted with CPU, cpuset, I/O, memory, hugetlb and PID controllers visible. |
| FUSE and overlay | The SSH user could open `/dev/fuse` read-write, and the kernel listed OverlayFS. No filesystem mounts were tested. |
| TUN and Kubernetes | The SSH user could open `/dev/net/tun` read-write. Earlier workers ran kernel-mode Tailscale and routed k0s pod traffic. [k0s trial](grok-tailscale-kubernetes.md) |
| Docker | The original session had no Docker CLI on PATH. A fresh Grok VM ran `hello-world` with Ubuntu's Docker Engine 29.1.3 and OverlayFS after starting `dockerd` directly under `tini`. Grok documents `fuse-overlayfs` and `iptables-legacy` for more complex setups. [Sortie Docker profile](../profiles/docker.md) · [Running Docker](https://docs.grok.com/build/agents-window/cloud-agent/setup#running-docker) |
| Desktop and GPU | An X11 socket was present, and Grok documents remote desktop control. The probe found no PCI display controller, `/dev/dri` or `/dev/nvidia*` devices. [Cloud Agent capabilities](https://docs.grok.com/build/agents-window/cloud-agent/capabilities#remote-desktop-control) |
| Nested virtualization | `/dev/kvm` was absent, and the guest exposed neither `vmx` nor `svm`. KVM acceleration was unavailable. Grok's Linux setup docs give no guarantee across VM profiles. [Cloud environment setup](https://docs.grok.com/build/agents-window/cloud-agent/setup) |
| eBPF | Kernel BTF was exposed at `/sys/kernel/btf/vmlinux`. No BPF program was loaded to test runtime support. |
| Direct networking | The live VM showed only loopback and link-local IPv6 addresses. Earlier workers reached UDP STUN servers but had no working internet IPv6 or direct worker-to-worker UDP in that trial. [Network trial](grok-cni-performance.md) |

```sh
sortie ssh ID 'uname -rm; ls -l /dev/kvm; grep -m1 -Eo "\b(vmx|svm)\b" /proc/cpuinfo || true'
```

## Results

Arithmetic means across 3 fresh Linux x86_64 VMs/provider (1 sample/metric/VM; same-VM noise floor unmeasured):

- SHA-256: 512 MiB/thread (all-vCPU compares 4 Grok vs 2 Antigravity vCPUs); memory copy: 64 MiB × 64.
- Disk: 256 MiB temp file, 1 MiB direct I/O + sync, 4,096 seeded QD1 random reads.
- HTTPS: connect + TLS + pinned 20,873,516-byte GitHub binary (non-200 or wrong byte count errors; measures fetch, not link bandwidth).

These samples predate reporting of CPU model, Python/SHA-256 impl (`_hashlib`/`_sha256`), curl/TLS/HTTP versions, load averages, and busy/stolen CPU-seconds (now emitted by `bench`); rerun before attributing differences to hardware.

| Metric | Grok 1 | Grok 2 | Grok 3 | Grok mean | Antigravity 1 | Antigravity 2 | Antigravity 3 | Antigravity mean |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| SHA-256, one thread (MiB/s) | 1748.32 | 1835.77 | 1835.29 | 1806.46 | 313.01 | 299.39 | 311.65 | 308.02 |
| SHA-256, all vCPUs (MiB/s) | 6280.87 | 6923.97 | 6228.77 | 6477.87 | 617.19 | 570.02 | 606.30 | 597.84 |
| Memory copy (MiB/s) | 14558.35 | 16176.75 | 15660.10 | 15465.07 | 4478.88 | 4556.43 | 4435.31 | 4490.21 |
| Sequential direct write + sync (MiB/s) | 1429.17 | 1486.40 | 1334.46 | 1416.68 | 292.14 | 331.52 | 308.36 | 310.67 |
| Sequential direct read (MiB/s) | 1828.54 | 2246.77 | 1930.43 | 2001.91 | 678.96 | 719.58 | 727.88 | 708.81 |
| 4 KiB random direct read, QD1 (IOPS) | 51402.12 | 87644.46 | 51220.21 | 63422.26 | 1448.32 | 1485.38 | 1520.89 | 1484.86 |
| 4 KiB random direct read, mean (µs/op) | 19.45 | 11.41 | 19.52 | 16.79 | 690.46 | 673.23 | 657.51 | 673.73 |
| HTTPS download (bytes/s) | 67454034 | 80863102 | 89772385 | 79363174 | 40369308 | 37544455 | 49768286 | 42560683 |
| HTTPS time to first byte (s) | 0.229101 | 0.184104 | 0.152714 | 0.188640 | 0.355172 | 0.338126 | 0.253540 | 0.315613 |
| HTTPS total time (s) | 0.309448 | 0.258134 | 0.232516 | 0.266699 | 0.517064 | 0.555968 | 0.419414 | 0.497482 |

## Reproduce

The `bench` profile runs the same workloads and sizes and ends with one JSON line of results: resolved sizes (`workload`), the profile's SHA-256 (`script_sha256`), UTC start time (`started_utc`), skipped steps (`skipped`), failed steps (`errors`; their partial numbers are dropped, so every metric comes from a completed step), `https_bytes` (the pinned 20,873,516) and `~`-collapsed paths. A shared report thus names the code, sizes and date behind it without the login user:

```sh
sortie run -d bench
sortie logs      # follow until the JSON line, then Ctrl-C
sortie rm        # keeps the log as logs/ID.log in the state dir
```

`--env-file` takes `BENCH_SCALE=small` for tiny sizes (not comparable; the report's `scale` and `workload` name what ran), `BENCH_SKIP_NET=1` to skip the HTTPS download (`skipped` names it), and `GEEKBENCH=6` to add the Geekbench 6 CPU result (`geekbench.binary_sha256` names the bytes behind the score, `geekbench.cpu_window_s` the busy and stolen CPU-seconds across that run, and a run that exits non-zero keeps its error and no score).

On Antigravity, where the agent refuses SSH, run `internal/remote/profile_bench.py` with `python3 -u` in the managed terminal.

See [k0s on Grok VMs](grok-tailscale-kubernetes.md) for private networking.
