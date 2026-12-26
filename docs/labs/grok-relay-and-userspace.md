# Grok VM location and userspace networking

## Placement and relay options

All 4 tested workers preferred Ashburn in Tailscale `netcheck` and returned Cloudflare `IAD`. Cursor lists egress block `3.41.214.64/26` as `anyrun-aws-use1-prod-96n7` (AWS `us-east-1`), identifying egress/relay region without exposing VM AZ or placement guarantees. [Cursor egress ranges](https://cursor.com/docs/ips.json) · [AWS IP ranges](https://docs.aws.amazon.com/vpc/latest/userguide/aws-ip-ranges.html)

Eight TCP connects per worker/endpoint had indistinguishable 0.63–0.68 ms medians across AWS `us-east-1`, `us-east-2`, and Hetzner Ashburn. A 2026-12-25 check found Grok VMs route TCP/443 through a local transparent proxy on the gateway answering in 0.04–0.28 ms, so TCP/443 connect times do not measure physical distance. Three 20 MiB Ashburn HTTPS range fetches/worker gave 1.34 and 1.58 Gbps medians (and 3×50 MB single-stream HTTPS to Cloudflare `IAD` measured 856–1,556 Mbps down / 434–918 Mbps up via the TCP proxy), showing bulk HTTPS capacity well above 23 Mbps without predicting UDP relay capacity.

## Regional EC2 peer relay

Headscale stays local; an AWS `us-east-1` relay VM runs Tailscale on static public IPv4 UDP 40000, with systemd running [scripts/grok-headscale-forward.sh](../../scripts/grok-headscale-forward.sh) over Tailcat for control traffic. Worker UDP transits EC2 end-to-end encrypted; direct local-host links stay intact. [Tailscale Peer Relays](https://tailscale.com/docs/features/peer-relay)

Upgraded Headscale 0.29.8 on a copy of the 0.28 DB (verifying all 4 pod routes before cutover; original container/volume kept for rollback), enrolled EC2 with the relay tag + worker grant `tailscale.com/cap/relay`, and ran `tailscale set --relay-server-port=40000 --relay-server-static-endpoints=PUBLIC_IP:40000`. Verify `peer-relay` via `tailscale ping`/`status`; public DERP stays fallback. [Headscale upgrade notes](https://headscale.net/stable/setup/upgrade/)

All 4 workers returned 20/20 UDP nonce probes to EC2 (underlay medians: 1.67, 2.11, 1.52, 1.12 ms).

### k0s worker comparison

Same 2 Grok workers/pod namespaces on public DERP (Ashburn from C, New York from D) vs EC2 `t4g.micro` peer relay (20 ICMP probes, five 4s single-stream TCP receiver runs after 1s warmup, one 5s 100 Mbps 1200B UDP test; paths confirmed before/after):

| Direction and endpoint | DERP RTT (ms) | EC2 RTT (ms) | DERP TCP (Mbps) | EC2 TCP (Mbps) | DERP UDP loss | EC2 UDP loss |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| C to D, node | 15.70 | 2.73 | 22.8 | 847.3 | 53.01% | 0.02% |
| C to D, pod | 15.75 | 2.69 | 22.8 | 645.4 | 53.05% | 0.00% |
| D to C, node | 15.90 | 2.53 | 22.8 | 662.2 | 55.89% | 0.02% |
| D to C, pod | 15.85 | 2.58 | 22.8 | 692.0 | 55.15% | 0.02% |

RTT and TCP are medians (0% ping loss; at 25 Mbps UDP loss was 0–0.17% DERP, 0–0.03% EC2; EC2 single-stream range 517–1,220 Mbps). Local host reached the k0s node over direct UDP at 257–258 ms and pods over HTTP.

A 90s 4-stream TCP test (C→D) on `t4g.micro` averaged 329 Mbps receiver (first/last 10 sender intervals: 1,085 / 178 Mbps; ENA logged 2,138 packet-rate and 0 bandwidth allowance events — burst behavior, not steady-state floor). [EC2 network credits and allowances](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/ec2-instance-network-bandwidth.html)

### EC2 sizing

Northern Virginia Linux on-demand (730 h/mo + 1 public IPv4 + 8 GiB gp3; traffic/credits excluded). [AWS Price List API](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/using-price-list-query-api.html) · [EC2 general purpose specs](https://docs.aws.amazon.com/ec2/latest/instancetypes/gp.html) · [Compute optimized specs](https://docs.aws.amazon.com/ec2/latest/instancetypes/co.html) · [IPv4 pricing](https://aws.amazon.com/vpc/pricing/) · [EBS pricing](https://aws.amazon.com/ebs/pricing/)

| Instance | Arm CPU | RAM | Network baseline | Monthly |
| --- | --- | ---: | ---: | ---: |
| `t4g.nano` | Graviton2 | 512 MiB | 32 Mbps | $7.36 |
| `t9g.nano` | Graviton5 | 512 MiB | 32 Mbps | $8.09 |
| `t4g.micro` | Graviton2 | 1 GiB | 64 Mbps | $10.42 |
| `t9g.micro` | Graviton5 | 1 GiB | 64 Mbps | $11.90 |
| `c6gn.medium` | Graviton2 | 2 GiB | 1.6 Gbps | $35.83 |

Repeated after resizing the same instance to `t9g.nano` (rebooted, same disk/IP/identity/workers; sequential runs, distinct credit histories):

| Direction and endpoint | Nano RTT (ms) | Nano TCP (Mbps, median and range) | Nano UDP loss at 100 Mbps |
| --- | ---: | ---: | ---: |
| C to D, node | 2.66 | 234.9 (203.0 to 1,421.8) | 0.01% |
| C to D, pod | 2.60 | 232.6 (220.6 to 1,055.8) | 0.00% |
| D to C, node | 2.63 | 207.6 (147.7 to 1,126.3) | 0.04% |
| D to C, pod | 2.51 | 215.3 (175.7 to 1,389.2) | 0.00% |

0% ping loss; 25 Mbps UDP loss 0–0.04%; 90s 4-stream average 305 Mbps receiver (first/last 10 sender intervals: 839 / 230 Mbps; 0 ENA allowance events).

`t9g.nano` delivers 93% of `t4g.micro`'s 90s parallel throughput at 78% fixed cost (best for light workloads); `t4g.micro` delivers ~3× repeated single-stream median and 2× baseline (better for large single TCP transfers). Credit-exhausted throughput and `t4g.nano`/`t9g.micro`/`c6gn.medium` were not benchmarked. [Later runs](#wireguard-hub-peer-relay-and-turn) benchmark `t4g.micro` (zero starting credits) and `c8gn.medium`.

## WireGuard hub, peer relay, and TURN

Measured 2026-12-25 between two fresh Grok VMs (`6.12.120+`, `us-east-1`). Each EC2 cell used a fresh on-demand instance in `us-east-1` (`standard` CPU credits on `t4g.micro`). WireGuard hub ran native kernel `wg0` on all three machines (UDP 40000; zero extra worker daemon). Peer relay ran Tailscale 1.106.6 (kernel TUN on workers) with disposable Headscale 0.29.8; `tailscale status` confirmed `active; peer-relay` both ways before and after every cell. Total EC2 TCP benchmark transfer: 134.8 GB (~$2.70 regional transfer).

Each cell shows A→B / B→A: RTT is mean of 20 ICMP probes (0% loss); TCP is receiver median (Mbps) of five 4 s 1-stream and three 4 s 4-stream runs after 1 s warmup; UDP loss is one 5 s run at 500 Mbps (1,200 B datagrams):

| Relay | MTU | RTT (ms) | TCP 1-stream | TCP 4-stream | UDP 500M loss |
| --- | ---: | ---: | ---: | ---: | ---: |
| `t4g.micro`, WireGuard | 1280 | 4.53 / 4.55 | 743 / 125 | 115 / 120 | 54.1% / 54.1% |
| `t4g.micro`, WireGuard | 1420 | 4.77 / 4.40 | 133 / 133 | 124 / 129 | 54.3% / 55.1% |
| `t4g.micro`, peer relay | 1280 | 4.81 / 5.35 | 203 / 183 | 199 / 217 | 19.1% / 31.4% |
| `t4g.micro`, peer relay | 1420 | 4.57 / 4.48 | 893 / 785 | 295 / 280 | 15.1% / 25.5% |
| `c8gn.medium`, WireGuard | 1280 | 4.31 / 4.18 | 1,004 / 1,086 | 1,117 / 1,210 | 0.12% / 0.32% |
| `c8gn.medium`, WireGuard | 1420 | 4.14 / 4.29 | 1,054 / 998 | 1,341 / 1,079 | 2.47% / 0.69% |
| `c8gn.medium`, peer relay | 1280 | 4.60 / 4.72 | 833 / 739 | 1,226 / 1,104 | 0.59% / 0.26% |
| `c8gn.medium`, peer relay | 1420 | 5.09 / 5.44 | 1,462 / 939 | 1,194 / 1,028 | 0.44% / 5.48% |

One 240 s sustained A→B run per cell at MTU 1420 (4 streams capped at 250 Mbps each = 1 Gbps aggregate):

| Relay | Mean (Mbps) | First / last 10 s | Hub CPU busy (steal) | ENA allowance events |
| --- | ---: | ---: | ---: | --- |
| `t4g.micro`, WireGuard | 120.6 | 192 / 113 | 49.8% (43.7%) | 657 `pps` |
| `t4g.micro`, peer relay | 232.2 | 349 / 225 | 44.8% (39.0%) | 219 `bw_in`, 0 `pps` |
| `c8gn.medium`, WireGuard | 1,000.0 (cap) | 1,000 / 1,000 | 60.8% (0.0%) | 0 |
| `c8gn.medium`, peer relay | 963.5 | 1,000 / 826 | 31.6% (0.0%) | 0 |

- **`t4g.micro` credit limit:** new T4g/T9g instances in `standard` credit mode [start with zero launch credits](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/burstable-performance-instances-standard-mode-concepts.html) (matching the earlier `grok-peer-relay` `i-0d6693bd3d7e04c74`, verified `CpuCredits: standard`; its credit balance during earlier runs is unknown, so the two `t4g.micro` sets are not directly comparable). Cloud-init boot also took ~2.5 min on `t4g.micro` vs ~45 s on `c8gn.medium`.
- **WireGuard hub vs peer relay:** peer relay skips hub crypto (~2× sustained rate on credit-limited `t4g.micro`, half the hub CPU on `c8gn.medium`, hub sees ciphertext only) but needs Headscale + Tailscale on every worker; WireGuard hub decrypts on your own ephemeral hub, held the full 1,000 Mbps cap with 0% decay, and needs no worker daemon.
- **Path MTU:** at inner MTU 1440, 1,500 B outer WireGuard packets crossed bidirectionally with 0 fragments (`FragCreates=0`, `ReasmReqds=0`) on hub and workers. The EC2 table does not isolate MTU gain because 1280 always ran before 1420 on the same instance and single-stream runs varied up to ~8× within a cell.

### UDP GRO forwarding

`rx-udp-gro-forwarding` on `c8gn.medium` (kernel `7.0.0-1021-aws`, MTU 1420) gave the WireGuard hub no reproducible gain. An initial A/B showed +15–26% single-stream TCP, but alternating off/on/off/on (two 5 s runs per state, 53.93 GB total) did not repeat it (mean A→B / B→A Mbps):

| Interface | Off #1 | On #2 | Off #3 | On #4 |
| --- | ---: | ---: | ---: | ---: |
| Public (`ens34`), 1-stream | 1,195 / 1,031 | 1,166 / 1,033 | 893 / 810 | 883 / 1,171 |
| Public (`ens34`), 4-stream | 1,242 / 1,142 | 1,297 / 1,336 | 1,447 / 1,244 | 1,344 / 1,419 |
| Tunnel (`sortie0`), 1-stream | 929 / 985 | 1,220 / 1,344 | 1,221 / 1,221 | 842 / 1,123 |
| Tunnel (`sortie0`), 4-stream | 1,480 / 1,621 | 1,592 / 1,429 | 1,136 / 1,247 | 1,481 / 1,567 |

In Linux 6.14/6.17 (`net/ipv4/udp_offload.c`), `rx-udp-gro-forwarding` skips packets matching a local UDP socket, which covers WireGuard traffic on `ens34`. [Kernel source](https://github.com/torvalds/linux/blob/v6.17/net/ipv4/udp_offload.c) Peer relay had only one single-pair run with the toggle on (1-stream dropped 1,462→653 Mbps A→B, 4-stream rose to 1,392/1,498 Mbps), which is inconclusive. Leave `rx-udp-gro-forwarding` unset.

### Cloudflare Realtime TURN, Mesh, and HTTPS bulk transfer

- **Cloudflare Realtime TURN + kernel WireGuard:** tested live with a 3.8 MB pure-Go RFC 5766 `ChannelBind` shim on one worker (~10% CPU, 6.6 MB RAM) and stock kernel `wg0` on the peer (UDP 3478; temp TURN key deleted after test). At MTU 1416: mean RTT 6.58 / 6.29 ms (5.9–6.6 ms), median 1-stream TCP 156.5 / 145.8 Mbps (burst 299 Mbps), 4-stream 145.7 / 136.9 Mbps, 60 s sustained TCP 155.5 Mbps avg (210 first 10 s → 145.3 last 10 s), UDP 190 Mbps 0.00% loss over 15 s (300 Mbps 0% 5 s burst). Raising MTU 1280→1416 increased steady TCP from 125–129 to 145–147 Mbps (+14.8%). Free up to 1 TB/mo ($0.05/GB after), but [Cloudflare's TURN FAQ](https://developers.cloudflare.com/realtime/turn/faq/) warns of packet loss above 50–100 Mbps or 5,000–10,000 PPS per client — treat as observed, not guaranteed capacity. Raw JSON was not retained; shim is not part of Sortie.
- **Cloudflare Mesh (evaluated, not benchmarked):** requires an extra client on every VM, its MASQUE transport defaults to UDP/443 (blocked on Grok VMs, forcing fallback UDP ports or TCP/443 through the local proxy), and docs cite 350–750 Mbps typical node capacity.
- **S3 / R2 HTTPS bulk transfer:** single-stream HTTPS to Cloudflare `IAD` (3×50 MB) measured 856–1,556 Mbps down and 434–918 Mbps up via the local TCP proxy — best for bulk datasets/artifacts rather than pod/RPC traffic.

### Verified AWS cost and option ranking

Verified from Dec 2026 AWS Cost Explorer (`us-east-1`): Grok ↔ EC2 traffic bills as `DataTransfer-Regional-Bytes` at **$0.01/GB per leg = $0.02/GB relayed** ($0 internet egress), public IPv4 is **$0.005/hr** ($3.65/mo), and 8 GiB gp3 EBS is **$0.64/mo** ($0.00088/hr).

| Instance (`us-east-1`) | Net baseline | On-demand/hr (total incl. IPv4 + 8G) | 24/7 monthly | Spot compute/hr (~total/hr) | 2 h run + 20 GB relayed |
| --- | ---: | ---: | ---: | ---: | ---: |
| `t9g.nano` | 32 Mbps | $0.00521 ($0.0111) | $8.09 | $0.0008 (~$0.0067) | ~$0.42 |
| `t4g.micro` | 64 Mbps | $0.00840 ($0.0143) | $10.42 | $0.0038 (~$0.0097) | ~$0.43 |
| `c6gn.medium` | 1.6 Gbps | $0.0432 ($0.0491) | $35.83 | $0.0072 (~$0.0131) | ~$0.50 ($0.43 Spot) |
| `c8gn.medium` | 3.125 Gbps | $0.0593 ($0.0652) | $47.58 | $0.0105 (~$0.0164) | ~$0.53 ($0.43 Spot) |

`c8gn.medium` costs less than `c7gn.medium` ($0.0624/hr compute) for the same 3.125 Gbps baseline. At a constant 1 Gbps, transfer ($9/hr) dwarfs compute ($0.065/hr). For a 2 h / 20 GB fleet run, upgrading `t4g.micro` → `c8gn.medium` adds ~$0.10 on-demand (~$0.004 Spot) while multiplying sustained WireGuard throughput 8.3×.

| Goal | Recommended option | Sustained TCP / RTT | Setup & cost |
| --- | --- | --- | --- |
| Best bang for buck + least setup | Ephemeral EC2 `c8gn.medium` kernel WG hub (MTU 1420) | 1,000+ Mbps / 4.2 ms | Zero Headscale, zero worker daemon; ~$0.065/hr (~$0.016 Spot) + $0.02/GB |
| Zero new setup on existing Headscale lab | Existing EC2 `t4g.micro` peer relay, bump worker MTU 1280→1420 | 232 Mbps (893 burst) / 4.5 ms | Keeps existing `grok-peer-relay`; $0.014/hr + $0.02/GB |
| Ciphertext-only gigabit (Headscale lab) | EC2 `c8gn.medium` Tailscale peer relay (MTU 1420) | 964 Mbps (1,462 burst) / 5.2 ms | Needs Headscale + Tailscale on workers; ~$0.065/hr + $0.02/GB |
| $0 infra, ≤1 TB/mo | Cloudflare Realtime TURN + kernel WG (MTU 1416) | 145–156 Mbps / 6.3 ms | Needs small TURN shim on 1 VM; above CF FAQ 50–100 Mbps caution |
| Bulk files / artifacts | S3 / R2 parallel HTTPS | 856–1,556 Mbps down | No tunnel overhead |

### Automated EC2 relay and Compose verification

An unmerged prototype on branch `ec2-relay` (`sortie-provider-ec2.sh`, `relay` profile, `relay-join.sh`, and top-level Compose `relay:` block) was live-verified on 2026-12-25 in `us-east-1` (account with no default VPC; single public subnet auto-discovered):

- **Compose `relay:` lifecycle:** `up -d` launched the EC2 `c8gn.medium` relay first and auto-enrolled two Grok workers (`SORTIE_RELAY_ADDRESS` + `sortie0` up before workload start, 1m18s total, 4.38–4.49 ms ping); `scale` added a third worker (4.0–4.7 ms ping); `rolling-update` replaced both workers one-by-one preserving slot IPs and passing remote `sortie0` healthchecks (4.17–4.26 ms ping); `reconcile` replaced a stopped worker (`exit 143`) with the same slot IP; `down` held the relay during a transient worker delete timeout and removed everything cleanly on retry.
- **EC2 Spot (`market=spot`):** `c8gn.medium` launched with `InstanceLifecycle=spot`, `InstanceInitiatedShutdownBehavior=terminate`, `sortie0` up, `sortie-lifetime.timer` armed, and clean `sortie rm`.
- **`max-lifetime` cost fuse:** a `t4g.micro` launched with `max-lifetime=10m` self-terminated (`terminated`, `User initiated`) within 36 s of its systemd `OnCalendar` deadline; removing the expired session's security group requires `sortie rm --force` because SSH is unreachable.
- **Least-privilege IAM policy:** tested verbatim on a temporary scoped IAM user (`AWS_CONFIG_FILE=/dev/null`, `AWS_SHARED_CREDENTIALS_FILE=/dev/null`); full `sortie run` + `sortie rm` (terminating instance and deleting SG under `aws:ResourceTag/sortie-session`) passed end-to-end.

## Tailcat over public DERP

Userspace TCP/UDP forwarding without a host TUN (loopback iperf3 across same worker pair, fixed DERP region, three 4s TCP runs/direction after 1s warmup, median receiver):

| Relay | Mean ping (15 samples) | TCP A to B | TCP B to A |
| --- | ---: | ---: | ---: |
| Ashburn | 9.44 ms | 22.19 Mbps | 22.28 Mbps |
| New York | 16.77 ms | 22.19 Mbps | 22.02 Mbps |

4 MiB HTTP via New York: 21.7 Mbps both ways. Tailcat fits single services; [kernel Tailscale CNI](grok-cni-performance.md) routed full pod CIDRs at ~23 Mbps on public DERP. [Tailcat](https://github.com/tailscale/tailcat)

## ZeroTier userspace sockets

Published `libzt` 1.8.4 wheel failed to import (undefined `LinuxNetLink`); native `libzt` at `a707ea6` worked after an include fix against a temp private ZeroTier One 1.14.2 controller (no system client or TUN). [ZeroTier socket API](https://docs.zerotier.com/sockets/)

Probes: 1-byte TCP RTT + three 4 MiB transfers/direction. With Tailscale interfaces visible: **14.99 ms** median RTT, **20.29 Mbps** up, **18.99 Mbps** down (SDK reported direct peer, possibly traversing Tailscale). Isolated (virtual NICs excluded, fresh identities, bound to physical guest NIC): relayed peer, **317.22 ms** median RTT (317.08–318.24 ms), **4.23 Mbps** up, **4.24 Mbps** down. [ZeroTier NAT and relaying](https://docs.zerotier.com/roots/#nat-behavior-and-relaying)

Local host → Grok VM over ZeroTier: **254.51 ms** median RTT, **1.67 Mbps** up (3 samples), **4.41 Mbps** down (2 completed; 3rd timed out). Carries app sockets without TUN; pod routing still needs a host NIC or forwarding adapter.

## Direct path to the local host

Local egress (`SIN`) reached both k0s workers via direct Tailscale UDP (20/20 ICMP to node and pod, ~250 ms RTT, pod overhead ≤1 ms). This host's own NAT is also symmetric; direct UDP relies on its router granting UPnP/NAT-PMP/PCP port mappings (hosts without port mapping may fall back to DERP):

| Worker | Median RTT to node / pod | Host to node / pod, one TCP stream | Node / pod to host, one TCP stream |
| --- | ---: | ---: | ---: |
| Worker C | 254 / 254 ms | 29.3 / 35.0 Mbps | 109.5 / 104.2 Mbps |
| Worker D | 249 / 250 ms | 23.6 / 32.4 Mbps | 96.8 / 96.3 Mbps |

Receiver medians of 5 runs (4 for host→C pod after 1 control drop; reverse column used iperf3 `-R` on host-initiated TCP because lab ACL allows worker→controller only on API/Konnectivity ports; host→worker had more TCP retransmits, cause unverified). Direct Tailscale is best for local transfers (an Ashburn relay would add a hop).

Worker-initiated median RTT (20 pings, 0% loss): C 253.0/253.5 ms (node/pod), D 237.0/238.5 ms; 10 fresh HTTPS calls to local k0s API: 254/238 ms TCP connect, 768/718 ms total.

Four TCP streams (3-run medians) raised node throughput to **128.1 / 184.4 Mbps** (host→C/D) and **441.1 / 488.6 Mbps** (reverse); RTT stayed long-haul-bound. Direct UDP at 50/90/150 Mbps delivered ~47.5 / 85.4–85.6 / 142.8 Mbps (host→worker) and ~50 / 90 / 150 Mbps (reverse); repeat at 150 Mbps on C gave 149.6 Mbps (0.30% loss) forward and 150.0 Mbps (0.00% loss) reverse (not a capacity limit).
