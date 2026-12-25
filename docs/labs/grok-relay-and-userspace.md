# Grok VM location and userspace networking

## Placement and relay options

All 4 tested workers preferred Ashburn in Tailscale `netcheck` and returned Cloudflare `IAD`. Cursor lists egress block `3.41.214.64/26` as `anyrun-aws-use1-prod-96n7` (AWS `us-east-1`), identifying egress/relay region without exposing VM AZ or placement guarantees. [Cursor egress ranges](https://cursor.com/docs/ips.json) · [AWS IP ranges](https://docs.aws.amazon.com/vpc/latest/userguide/aws-ip-ranges.html)

Eight TCP connects per worker/endpoint had indistinguishable 0.63–0.68 ms medians across AWS `us-east-1`, `us-east-2`, and Hetzner Ashburn (insufficient to prove physical placement). Three 20 MiB Ashburn HTTPS range fetches/worker gave 1.34 and 1.58 Gbps medians (workers easily exceed 23 Mbps).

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

`t9g.nano` delivers 93% of `t4g.micro`'s 90s parallel throughput at 78% fixed cost (best for light workloads); `t4g.micro` delivers ~3× repeated single-stream median and 2× baseline (better for large single TCP transfers). Credit-exhausted throughput and `t4g.nano`/`t9g.micro`/`c6gn.medium` were not benchmarked.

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

Local egress (`SIN`) reached both k0s workers via direct Tailscale UDP (20/20 ICMP to node and pod, ~250 ms RTT, pod overhead ≤1 ms):

| Worker | Median RTT to node / pod | Host to node / pod, one TCP stream | Node / pod to host, one TCP stream |
| --- | ---: | ---: | ---: |
| Worker C | 254 / 254 ms | 29.3 / 35.0 Mbps | 109.5 / 104.2 Mbps |
| Worker D | 249 / 250 ms | 23.6 / 32.4 Mbps | 96.8 / 96.3 Mbps |

Receiver medians of 5 runs (4 for host→C pod after 1 control drop; reverse column used iperf3 `-R` on host-initiated TCP because lab ACL allows worker→controller only on API/Konnectivity ports; host→worker had more TCP retransmits, cause unverified). Direct Tailscale is best for local transfers (an Ashburn relay would add a hop).

Worker-initiated median RTT (20 pings, 0% loss): C 253.0/253.5 ms (node/pod), D 237.0/238.5 ms; 10 fresh HTTPS calls to local k0s API: 254/238 ms TCP connect, 768/718 ms total.

Four TCP streams (3-run medians) raised node throughput to **128.1 / 184.4 Mbps** (host→C/D) and **441.1 / 488.6 Mbps** (reverse); RTT stayed long-haul-bound. Direct UDP at 50/90/150 Mbps delivered ~47.5 / 85.4–85.6 / 142.8 Mbps (host→worker) and ~50 / 90 / 150 Mbps (reverse); repeat at 150 Mbps on C gave 149.6 Mbps (0.30% loss) forward and 150.0 Mbps (0.00% loss) reverse (not a capacity limit).
