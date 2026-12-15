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

On 2026-12-12, synchronized SSH checks verified **at least 905 VMs running at once** on one account identified as Ultra by the Grok CLI. Grok later listed 1,000 running agents in a single snapshot. The VM limit remains unknown.

The test started with no running agents and used Grok Build’s **Start from scratch** flow without a repository. Grok confirmed 1,003 agents across the run. SSH reached 909 distinct tailcat addresses over the full run.

| Shared check starting at 11:13:42 UTC | Count |
| --- | ---: |
| SSH endpoint assignments targeted | 911 |
| Guests scheduled to write timestamps | 910 |
| Matching timestamp pairs read over SSH | 907 |
| Distinct concurrent VMs after subtracting both repeated assignments | **905** |

The launcher checked guest clocks and scheduled two timestamp writes five seconds apart. Each matching pair bracketed the same interval, so the launcher could read the results later. The count excludes both possible duplicates even if they failed to return a pair.

Provisioning stalled near 1,000 running agents. New browser IDs stayed absent from provider lookups even after a serial retry and a retry after archiving one test agent. Grok returned no explicit concurrency refusal.

Some guests still answered SSH after archival. Cleanup archived all 1,003 test agents and deleted their conversations. All eight sampled endpoints were then unreachable.

### Earlier Ultra run

On 2026-12-11, an Ultra account reached 544 concurrent Grok agents, including five existing VMs. Sortie verified SSH on 519 VMs with distinct tailcat addresses. The test used detached shell profiles, keepalive polling and batched address lookups. The operator stopped before any refusal, leaving the Ultra cap unknown. Grok publishes Ultra's shared weekly model allowance, but gives no concurrent VM count. [Grok Build plans](https://docs.grok.com/build/agents-window/models-and-pricing#plans)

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

Arithmetic means from three fresh Linux x86_64 VMs per provider, one pass per VM. Each metric has one sample per machine. Without same-VM repeats, the noise floor is unknown. Differences smaller than same-VM variation cannot distinguish providers.

- SHA-256 processed 512 MiB per thread. The all-vCPU row compares whole machines (4 Grok vCPUs, 2 Antigravity). Memory copied 64 MiB 64 times.
- Disk used a 256 MiB temporary file, 1 MiB direct I/O, a write sync and 4,096 seeded random reads at QD1.
- HTTPS timed connection, TLS and transfer of a pinned 20,873,516-byte GitHub release binary. Any status other than HTTP 200 or byte count other than 20,873,516 yields an error. The rate measures the fetch rather than link bandwidth.

Storage caches, location and load can affect results. These samples predate CPU model, Python version, SHA-256 implementation (OpenSSL `_hashlib` or CPython `_sha256`) and curl version with TLS and HTTP libraries. Current `bench` reports those fields, load averages before and after timed steps, and busy and stolen CPU-seconds during them. The minute-scale load average changes slowly relative to the steps. Rerun before attributing a rate difference to the chip.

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

The `bench` profile runs the same workloads and sizes and ends with one JSON line of results, which carries the resolved sizes (`workload`), the profile's SHA-256 (`script_sha256`), the UTC time it started (`started_utc`), the steps it skipped (`skipped`), the steps that failed (`errors`, whose partial numbers are dropped, so every metric belongs to a step that completed) and `~`-collapsed paths, so a shared report names the code, sizes and date behind it without the login user, and `https_bytes` is the pinned 20,873,516:

```sh
sortie run -d bench
sortie logs      # follow until the JSON line, then Ctrl-C
sortie rm        # keeps the log as logs/ID.log in the state dir
```

`--env-file` takes `BENCH_SCALE=small` for tiny sizes (not comparable; the report's `scale` and `workload` name what ran), `BENCH_SKIP_NET=1` to skip the HTTPS download (`skipped` names it), and `GEEKBENCH=6` to add the Geekbench 6 CPU result (`geekbench.binary_sha256` names the bytes behind the score, `geekbench.cpu_window_s` the busy and stolen CPU-seconds across that run, and a run that exits non-zero keeps its error and no score).

On Antigravity, where the agent refuses SSH, run `internal/remote/profile_bench.py` with `python3 -u` in the managed terminal.

See [k0s on Grok VMs](grok-tailscale-kubernetes.md) for private networking.
