# Grok VM location and userspace networking

[Iroh P2P on Grok VMs](iroh-p2p.md) covers QUIC path selection, throughput, and reconnects.

## Placement and relay options

4/4 tested workers preferred Ashburn (`netcheck`) and returned Cloudflare `IAD`. Cursor egress `3.41.214.64/26` = `anyrun-aws-use1-prod-96n7` (AWS `us-east-1`; egress/relay region only, no VM AZ/placement guarantee). [Cursor egress](https://cursor.com/docs/ips.json) · [AWS IP ranges](https://docs.aws.amazon.com/vpc/latest/userguide/aws-ip-ranges.html)

8 TCP connects/worker/endpoint: 0.63–0.68 ms medians across AWS `us-east-1`, `us-east-2`, Hetzner Ashburn. 2026-12-25: Grok VMs route TCP/443 via local transparent gateway proxy (0.04–0.28 ms) → TCP/443 connect ≠ physical distance. 3×20 MiB Ashburn HTTPS range fetches/worker: 1.34, 1.58 Gbps medians; 3×50 MB 1-stream HTTPS to Cloudflare `IAD`: 856–1,556 Mbps down / 434–918 Mbps up via TCP proxy (bulk HTTPS >>23 Mbps; doesn't predict UDP relay).

## Regional EC2 peer relay

Local Headscale; AWS `us-east-1` relay VM runs Tailscale on static pub IPv4 UDP 40000; systemd runs [grok-headscale-forward.sh](../../scripts/grok-headscale-forward.sh) over Tailcat for control. Worker UDP E2E-encrypted via EC2; direct local-host links intact. [Peer Relays](https://tailscale.com/docs/features/peer-relay)

Upgraded Headscale 0.29.8 on copy of 0.28 DB (4 pod routes verified pre-cutover; orig container/vol kept for rollback), enrolled EC2 w/ relay tag + worker grant `tailscale.com/cap/relay`, ran `tailscale set --relay-server-port=40000 --relay-server-static-endpoints=PUBLIC_IP:40000`. Verify `peer-relay` via `tailscale ping`/`status`; public DERP fallback. [Headscale upgrade](https://headscale.net/stable/setup/upgrade/)

4/4 workers returned 20/20 UDP nonce probes to EC2 (underlay medians: 1.67, 2.11, 1.52, 1.12 ms).

### k0s worker comparison

Same 2 Grok workers/pod ns: public DERP (Ashburn from C, NY from D) vs EC2 `t4g.micro` peer relay (20 ICMP, 5×4s 1-stream TCP rx 1s warmup, 1×5s 100 Mbps 1200B UDP; paths confirmed pre/post; medians, 0% ping loss):

|Path|DERP RTT (ms)|EC2 RTT (ms)|DERP TCP (Mbps)|EC2 TCP (Mbps)|DERP UDP loss|EC2 UDP loss|
|---|---:|---:|---:|---:|---:|---:|
|C→D node|15.70|2.73|22.8|847.3|53.01%|0.02%|
|C→D pod|15.75|2.69|22.8|645.4|53.05%|0.00%|
|D→C node|15.90|2.53|22.8|662.2|55.89%|0.02%|
|D→C pod|15.85|2.58|22.8|692.0|55.15%|0.02%|

25 Mbps UDP loss: 0–0.17% DERP, 0–0.03% EC2; EC2 1-stream range 517–1,220 Mbps. Local host→k0s node direct UDP 257–258 ms, pods HTTP. 90s 4-stream TCP (C→D) on `t4g.micro`: 329 Mbps rx avg (first/last 10 sender intervals: 1,085 / 178 Mbps; ENA: 2,138 packet-rate, 0 bandwidth allowance events: burst, not steady-state floor). [EC2 network credits](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/ec2-instance-network-bandwidth.html)

### EC2 sizing

N. Virginia Linux on-demand (730 h/mo + 1 pub IPv4 + 8 GiB gp3; excl. traffic/credits). [Price List](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/using-price-list-query-api.html) · [GP specs](https://docs.aws.amazon.com/ec2/latest/instancetypes/gp.html) · [CO specs](https://docs.aws.amazon.com/ec2/latest/instancetypes/co.html) · [IPv4](https://aws.amazon.com/vpc/pricing/) · [EBS](https://aws.amazon.com/ebs/pricing/)

|Instance|Arm CPU|RAM|Net baseline|Monthly|
|---|---|---:|---:|---:|
|`t4g.nano`|Graviton2|512 MiB|32 Mbps|$7.36|
|`t9g.nano`|Graviton5|512 MiB|32 Mbps|$8.09|
|`t4g.micro`|Graviton2|1 GiB|64 Mbps|$10.42|
|`t9g.micro`|Graviton5|1 GiB|64 Mbps|$11.90|
|`c6gn.medium`|Graviton2|2 GiB|1.6 Gbps|$35.83|

Resized same instance→`t9g.nano` (rebooted, same disk/IP/id/workers; seq runs, distinct credit histories; 0% ping loss, 25 Mbps UDP loss 0–0.04%):

|Path|RTT (ms)|TCP median (range) Mbps|100M UDP loss|
|---|---:|---:|---:|
|C→D node|2.66|234.9 (203.0–1,421.8)|0.01%|
|C→D pod|2.60|232.6 (220.6–1,055.8)|0.00%|
|D→C node|2.63|207.6 (147.7–1,126.3)|0.04%|
|D→C pod|2.51|215.3 (175.7–1,389.2)|0.00%|

90s 4-stream: 305 Mbps rx avg (first/last 10 sender: 839 / 230 Mbps; 0 ENA events). `t9g.nano`: 93% of `t4g.micro` 90s parallel @ 78% fixed cost (light workloads); `t4g.micro`: ~3× 1-stream median, 2× baseline (large single TCP). Credit-exhausted & `t4g.nano`/`t9g.micro`/`c6gn.medium` unbenchmarked. [Later runs](#wireguard-hub-peer-relay-and-turn) benchmark `t4g.micro` (0 launch credits) & `c8gn.medium`.

## WireGuard hub, peer relay, and TURN

2026-12-25: 2 fresh Grok VMs (`6.12.120+`, `us-east-1`), fresh on-demand `us-east-1` EC2/cell (`standard` CPU credits on `t4g.micro`). WG hub: native kernel `wg0` on all 3 (UDP 40000, no extra worker daemon). Peer relay: Tailscale 1.106.6 (kernel TUN) + disposable Headscale 0.29.8 (`tailscale status` confirmed `active; peer-relay` both ways pre/post every cell). Total EC2 TCP: 134.8 GB (~$2.70 regional).

A→B / B→A: RTT = 20 ICMP mean (0% loss); TCP = rx median (Mbps) 5×4s 1-stream, 3×4s 4-stream (1s warmup); UDP = 1×5s 500 Mbps (1,200 B):

|Relay|MTU|RTT (ms)|TCP 1-st|TCP 4-st|UDP 500M loss|
|---|---:|---:|---:|---:|---:|
|`t4g.micro` WG|1280|4.53/4.55|743/125|115/120|54.1%/54.1%|
|`t4g.micro` WG|1420|4.77/4.40|133/133|124/129|54.3%/55.1%|
|`t4g.micro` relay|1280|4.81/5.35|203/183|199/217|19.1%/31.4%|
|`t4g.micro` relay|1420|4.57/4.48|893/785|295/280|15.1%/25.5%|
|`c8gn.medium` WG|1280|4.31/4.18|1,004/1,086|1,117/1,210|0.12%/0.32%|
|`c8gn.medium` WG|1420|4.14/4.29|1,054/998|1,341/1,079|2.47%/0.69%|
|`c8gn.medium` relay|1280|4.60/4.72|833/739|1,226/1,104|0.59%/0.26%|
|`c8gn.medium` relay|1420|5.09/5.44|1,462/939|1,194/1,028|0.44%/5.48%|

240s sustained A→B, MTU 1420 (4×250 Mbps cap = 1 Gbps):

|Relay|Mean (Mbps)|First/last 10s|Hub CPU (steal)|ENA events|
|---|---:|---:|---:|---:|
|`t4g.micro` WG|120.6|192/113|49.8% (43.7%)|657 `pps`|
|`t4g.micro` relay|232.2|349/225|44.8% (39.0%)|219 `bw_in`, 0 `pps`|
|`c8gn.medium` WG|1,000.0 (cap)|1,000/1,000|60.8% (0.0%)|0|
|`c8gn.medium` relay|963.5|1,000/826|31.6% (0.0%)|0|

- **`t4g.micro` credits:** new T4g/T9g `standard` [start with 0 launch credits](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/burstable-performance-instances-standard-mode-concepts.html) (matches earlier `grok-peer-relay` `i-0d6693bd3d7e04c74`, `CpuCredits: standard`; prior balance unknown → sets not directly comparable). Cloud-init boot: ~2.5m `t4g.micro` vs ~45s `c8gn.medium`.
- **WG hub vs peer relay:** peer relay skips hub crypto (~2× sustained on credit-limited `t4g.micro`, ½ hub CPU on `c8gn.medium`, ciphertext-only hub) but requires Headscale+Tailscale/worker; WG hub decrypts on ephemeral hub, held 1,000 Mbps cap (0% decay), no worker daemon.
- **Path MTU:** inner 1440 → 1,500 B outer WG crossed bidir w/ 0 frags (`FragCreates=0`, `ReasmReqds=0`) hub+workers. Table doesn't isolate MTU gain (1280 always preceded 1420 on same instance; 1-stream varied ≤8×/cell).

### UDP GRO forwarding

`rx-udp-gro-forwarding` on `c8gn.medium` (`7.0.0-1021-aws`, MTU 1420): no reproducible WG hub gain. Initial A/B +15–26% 1-stream TCP; alternating off/on/off/on (2×5s/state, 53.93 GB) did not repeat (mean A→B/B→A Mbps):

|Interface|Off #1|On #2|Off #3|On #4|
|---|---:|---:|---:|---:|
|Public (`ens34`) 1-st|1,195/1,031|1,166/1,033|893/810|883/1,171|
|Public (`ens34`) 4-st|1,242/1,142|1,297/1,336|1,447/1,244|1,344/1,419|
|Tunnel (`sortie0`) 1-st|929/985|1,220/1,344|1,221/1,221|842/1,123|
|Tunnel (`sortie0`) 4-st|1,480/1,621|1,592/1,429|1,136/1,247|1,481/1,567|

In Linux 6.14/6.17 (`net/ipv4/udp_offload.c`), the toggle skips packets matching a local UDP socket (covers WG on `ens34`) [Kernel source](https://github.com/torvalds/linux/blob/v6.17/net/ipv4/udp_offload.c). Peer relay single-pair on: 1-stream 1,462→653 A→B, 4-stream 1,392/1,498 (inconclusive). Leave unset.

### Cloudflare Realtime TURN, Mesh, and HTTPS bulk transfer

- **CF Realtime TURN + kernel WG:** live w/ 3.8 MB pure-Go RFC 5766 `ChannelBind` shim on 1 worker (~10% CPU, 6.6 MB RAM) + stock `wg0` peer (UDP 3478; temp TURN key deleted). MTU 1416: RTT 6.58/6.29 ms (5.9–6.6), 1-stream TCP 156.5/145.8 Mbps (burst 299), 4-stream 145.7/136.9, 60s sustained 155.5 avg (210 first 10s→145.3 last 10s), UDP 190 Mbps 0.00% loss/15s (300 Mbps 0%/5s burst). MTU 1280→1416: steady TCP 125–129→145–147 Mbps (+14.8%). Free ≤1 TB/mo ($0.05/GB after); [CF TURN FAQ](https://developers.cloudflare.com/realtime/turn/faq/) warns loss >50–100 Mbps or 5,000–10,000 PPS/client; treat our figures as observed, not guaranteed, capacity. Raw JSON unretained; shim not in Sortie.
- **CF Mesh (evaluated, unbenchmarked):** extra client/VM; MASQUE defaults UDP/443 (blocked on Grok→fallback UDP or TCP/443 proxy); docs 350–750 Mbps typical/node.
- **S3/R2 HTTPS bulk:** see [Placement and relay options](#placement-and-relay-options) (bulk datasets/artifacts, not pod/RPC).

### Verified AWS cost and option ranking

Dec 2026 AWS Cost Explorer (`us-east-1`): Grok↔EC2 `DataTransfer-Regional-Bytes` $0.01/GB/leg = **$0.02/GB relayed** ($0 internet egress); pub IPv4 **$0.005/hr** ($3.65/mo); 8 GiB gp3 **$0.64/mo** ($0.00088/hr).

|Instance (`us-east-1`)|Net|OD/hr (total w/ IPv4+8G)|24/7 mo|Spot/hr (~total/hr)|2h+20GB|
|---|---:|---:|---:|---:|---:|
|`t9g.nano`|32Mbps|$0.00521 ($0.0111)|$8.09|$0.0008 (~$0.0067)|~$0.42|
|`t4g.micro`|64Mbps|$0.00840 ($0.0143)|$10.42|$0.0038 (~$0.0097)|~$0.43|
|`c6gn.medium`|1.6Gbps|$0.0432 ($0.0491)|$35.83|$0.0072 (~$0.0131)|~$0.50 ($0.43 Spot)|
|`c8gn.medium`|3.125Gbps|$0.0593 ($0.0652)|$47.58|$0.0105 (~$0.0164)|~$0.53 ($0.43 Spot)|

`c8gn.medium` costs less than `c7gn.medium` ($0.0624/hr compute) same 3.125 Gbps. At 1 Gbps constant, transfer ($9/hr) >> compute ($0.065/hr). 2h/20GB run: `t4g.micro`→`c8gn.medium` +~$0.10 OD (~$0.004 Spot) for 8.3× sustained WG.

|Goal|Option|Sustained TCP / RTT|Setup & cost|
|---|---|---|---|
|Best value + least setup|Ephemeral `c8gn.medium` kernel WG hub (MTU 1420)|1,000+ Mbps / 4.2 ms|No Headscale/worker daemon; ~$0.065/hr (~$0.016 Spot)+$0.02/GB|
|Zero new setup (Headscale lab)|Existing `t4g.micro` peer relay, worker MTU 1280→1420|232 Mbps (893 burst) / 4.5 ms|Keeps `grok-peer-relay`; $0.014/hr+$0.02/GB|
|Ciphertext-only 1G (Headscale)|`c8gn.medium` Tailscale peer relay (MTU 1420)|964 Mbps (1,462 burst) / 5.2 ms|Headscale+Tailscale/worker; ~$0.065/hr+$0.02/GB|
|$0 infra, ≤1 TB/mo|CF Realtime TURN + kernel WG (MTU 1416)|145–156 Mbps / 6.3 ms|TURN shim on 1 VM; >CF FAQ 50–100 Mbps caution|
|Bulk files/artifacts|S3/R2 parallel HTTPS|856–1,556 Mbps down|No tunnel overhead|

### Automated EC2 relay and Compose verification

The [relay profile](../profiles/relay.md) and [EC2 provider](../backend/ec2.md) (`sortie-provider-ec2.sh`, `relay-join.sh`, top-level Compose `relay:`), live 2026-12-25 `us-east-1` (no default VPC; single pub subnet auto-discovered):

- **Compose `relay:`:** `up -d` launched `c8gn.medium` first, auto-enrolled 2 Grok workers (`SORTIE_RELAY_ADDRESS`+`sortie0` pre-workload, 1m18s total, 4.38–4.49 ms ping); `scale` +3rd worker (4.0–4.7 ms); `rolling-update` replaced both 1-by-1 preserving slot IPs + remote `sortie0` healthchecks (4.17–4.26 ms); `reconcile` replaced stopped worker (`exit 143`) same slot IP; `down` held relay on transient worker delete timeout, clean on retry.
- **Spot (`market=spot`):** `c8gn.medium` `InstanceLifecycle=spot`, `InstanceInitiatedShutdownBehavior=terminate`, `sortie0` up, `sortie-lifetime.timer` armed, clean `sortie rm`.
- **`max-lifetime` fuse:** `t4g.micro` `max-lifetime=10m` self-terminated (`terminated`, `User initiated`) ≤36s of systemd `OnCalendar`; expired SG removal needs `sortie rm --force` (SSH unreachable).
- **Least-privilege IAM:** verbatim on temp scoped IAM user (`AWS_CONFIG_FILE=/dev/null`, `AWS_SHARED_CREDENTIALS_FILE=/dev/null`); `sortie run`+`sortie rm` (terminate+delete SG under `aws:ResourceTag/sortie-session`) passed E2E.

## Tailcat over public DERP

Userspace TCP/UDP w/o host TUN (loopback iperf3 same pair, fixed DERP, 3×4s TCP/dir 1s warmup, median rx):

|Relay|Mean ping (15)|TCP A→B|TCP B→A|
|---|---:|---:|---:|
|Ashburn|9.44 ms|22.19 Mbps|22.28 Mbps|
|New York|16.77 ms|22.19 Mbps|22.02 Mbps|

4 MiB HTTP NY: 21.7 Mbps both ways. Single services; [kernel Tailscale CNI](grok-cni-performance.md) ~23 Mbps full pod CIDRs on public DERP. [Tailcat](https://github.com/tailscale/tailcat)

## iroh userspace QUIC

See [iroh P2P QUIC experiments](iroh-p2p.md) for live 2027-01-02 `iroh 1.7.0` and `iroh-relay 1.7.0` measurements across Host <-> Grok VM (1.7 s direct UDP hole punch, up to 440.5 Mbps with a 16 MiB QUIC window, ~0.05 MiB/multiplexed tunnel, 0 TUN FDs) and Grok VM <-> Grok VM (forced relayed by Grok APDM NAT; 0.38 to 0.39 Mbps on n0 public `use1-1` relay vs 869 to 881 Mbps on an unthrottled self-hosted `iroh-relay 1.7.0` in 4.7 MiB RSS).

## ZeroTier userspace sockets

`libzt` 1.8.4 wheel failed import (undef `LinuxNetLink`); native `libzt` `a707ea6` worked w/ include fix vs temp private ZeroTier One 1.14.2 controller (no system client/TUN). [ZeroTier socket API](https://docs.zerotier.com/sockets/)

Probes: 1B TCP RTT + 3×4 MiB/dir. Tailscale ifaces visible: **14.99 ms** median RTT, **20.29** up / **18.99 Mbps** down (SDK direct peer, possibly via Tailscale). Isolated (virtual NICs excl., fresh IDs, bound physical guest NIC): relayed, **317.22 ms** median (317.08–318.24), **4.23** up / **4.24 Mbps** down. [ZeroTier NAT](https://docs.zerotier.com/roots/#nat-behavior-and-relaying)

Local→Grok VM: **254.51 ms** median, **1.67 Mbps** up (3), **4.41 Mbps** down (2 ok; 3rd timed out). App sockets w/o TUN; pod routing still needs host NIC/forwarding adapter.

## Direct path to the local host

Local egress (`SIN`)→both k0s workers direct Tailscale UDP (20/20 ICMP node/pod, ~250 ms RTT, pod overhead ≤1 ms). Host NAT symmetric; direct UDP relies on router UPnP/NAT-PMP/PCP port mappings (hosts without it may fall back to DERP):

|Worker|Median RTT node/pod|Host→node/pod 1-st TCP|Node/pod→host 1-st TCP|
|---|---:|---:|---:|
|C|254/254 ms|29.3/35.0 Mbps|109.5/104.2 Mbps|
|D|249/250 ms|23.6/32.4 Mbps|96.8/96.3 Mbps|

Rx medians of 5 runs (4 host→C pod after 1 ctrl drop; rev = iperf3 `-R` host-initiated since lab ACL allows worker→controller only API/Konnectivity; host→worker more TCP retransmits, cause unverified). Direct Tailscale best for local transfers (Ashburn relay adds hop).

Worker-initiated median RTT (20 pings, 0% loss): C 253.0/253.5 ms (node/pod), D 237.0/238.5 ms; 10 fresh HTTPS to local k0s API: 254/238 ms TCP connect, 768/718 ms total.

4 TCP streams (3-run medians): **128.1 / 184.4 Mbps** (host→C/D), **441.1 / 488.6 Mbps** (rev); RTT long-haul-bound. Direct UDP 50/90/150 Mbps: ~47.5 / 85.4–85.6 / 142.8 Mbps (fwd), ~50 / 90 / 150 Mbps (rev); 150 Mbps repeat on C: 149.6 Mbps (0.30% loss) fwd, 150.0 Mbps (0.00% loss) rev (not capacity limit).
