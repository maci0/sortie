# Grok k0s network performance

k0s uses `bridge` + `host-local` CNI + kernel Tailscale pod routes. Local k8s API & Headscale; cross-worker traffic via worker-to-worker Tailscale. [Setup](grok-tailscale-kubernetes.md) · [Location & relays](grok-relay-and-userspace.md)

## Can the data path be relay-free?

Grok workers passed UDP STUN w/ dst-dependent mappings, no port mapping, no internet IPv6, duplicate private IPs; direct UDP 0/299 each way, kernel WG never handshook (needs predictable port mappings, which Grok NAT does not provide). [Tailscale NAT traversal](https://tailscale.com/blog/how-nat-traversal-works)

2026-12-25 follow-up pair:
- **NAT pool & NIC:** identical `enp0s3` (`172.30.0.2/24`, gw `172.30.0.1`, MAC `82:2b:38:3d:bc:d0`), hops `10.44.237.91` (~0.3 ms)→`10.44.3.214` (~2.3 ms), shared 8 EIPs `3.41.220.{67,86,90,91,92,93,94,101}` ($8 \times 64{,}512 = 516{,}096$ endpoints; later pair used sibling 8-EIP pool `.{64,66,84,85,87,88,98,99}`).
- **5-tuple APDM:** ext IP+port changed per distinct `(dst_ip, dst_port)` (UDP+TCP). Random across flows; same 5-tuple post-130 s idle kept EIP, shifted `+594`/`+1,721` ports (consistent with RFC 6056-style allocation + slow counter).
- **Filtering:** non-EIF (0/5 external UDP reached live STUN mappings while valid). ADF vs APDF & shared-EIP hairpinning unproven.
- **Idle timeout & flow guard:** replied UDP survived 110 s, expired by 130 s (25 s WG keepalive holds). 100 unreplied distinct-port UDP probes triggered ~60 s outbound new-flow block (recovered `t+~70 s`); at 100/60 s, expected birthday-spray wait ~7 h one-way (ADF) or ~50 yr (APDF).
- **Ports/protocols/DNS/kernel:** UDP/443 appears blocked (0/3 VM vs 3/3 local to `46.225.95.169:443`), UDP/53 unanswered (`162.159.207.0:53`), UDP 3478 & 40000 work. No internet IPv6 (`ENETUNREACH`), NAT-PMP/SSDP, ICMP Echo, GRE, ESP, SCTP, UDP-Lite, 6in4, ICMP quoted-header checksum leak. DNS `198.18.0.53` returns fake `198.18.128.x` dropping UDP (use raw IPv4 literals for STUN/TURN). Guest Linux `6.12.120+` has kernel `wg0`, lacks `tcp_bbr`/`sch_fq` (`reno`/`cubic` only).
- **Path MTU & `0/299` caveat:** 1,500 B UDP DF=1 reached CF/Google; 1,500 B outer WG crossed EC2 bidir @ inner MTU 1440 w/ 0 frags. Sim: unsync plain UDP/TCP fails even on port-preserving NATs w/o low-TTL opening (`0/299` alone inconclusive), but 5-tuple APDM + non-EIF + flow guard make direct Grok↔Grok impractical.

No VPC peering or customer PSC; enterprise PrivateLink = HTTPS Git/registry/webhooks only (no SSH/custom ports/IPv6-only); desktop forwarding proxies to local client; none provides a shared routable subnet or inbound UDP endpoint. [Enterprise net](https://docs.grok.com/build/agents-window/enterprise/network-configuration#private-connectivity) · [Private connectivity](https://docs.grok.com/build/agents-window/cloud-agent/private-connectivity) · [Port fwd](https://docs.grok.com/build/agents-window/cloud-agent/setup#preview-the-running-app)

Relay-free option: self-hosted workers (e.g. spot VMs) in 1 private VPC/LAN w/ native pod CIDR routing (control plane can stay local). On managed pools, colocate latency-sensitive pods via hostname pod affinity, where failure/capacity rules allow. [Managed vs self-hosted](https://docs.grok.com/build/agents-window/cloud-agent/self-hosted/choose-runtime) · [Pod affinity](https://kubernetes.io/docs/concepts/scheduling-eviction/assign-pod-node/#inter-pod-affinity-and-anti-affinity)

Same-worker k0s pod traffic: **0.045 ms** avg, saturated **2 Gbps** cap in 3/3 runs (lower bound).

## Same workers, node versus pod

2026-12-09 (Alpine on host/pod net; 12 ICMP + 5×4s 1-st TCP iperf3/dir 1s warmup; rx Mbps; 0% ping loss):
- **Node IP:** 15.18 / 15.41 ms mean RTT (A→B / B→A), **22.82 Mbps** median (22.72–22.95)
- **Pod IP:** 15.23 / 15.44 ms, **22.80 Mbps** median (22.80–22.90)

Pod RTT within 0.06 ms of node; ~22.8 Mbps = public DERP throttle. [Tailscale perf](https://tailscale.com/docs/reference/troubleshooting/poor-performance-tailnet) k0s 4-stream: 22.51 Mbps median (3 runs); UDP 10/22/30 Mbps delivered ~10/~22/23.17 Mbps. IPv4 DF ICMP passed 1280 B, failed 1281 (Tailscale default TUN MTU, not 1500 B underlay); match pod MTU to Tailscale.

## Regional relay comparison

Same k0s workers; confirmed relay both ways pre-run (12 pod pings + 3 TCP/dir): **Ashburn** **8.58 / 10.55 ms** RTT, 22.89 Mbps; **New York** **16.07 / 16.07 ms**, 22.80 Mbps. Ashburn halved DERP RTT; both capped ~23 Mbps. Active UDP: [EC2 peer relay](grok-relay-and-userspace.md#regional-ec2-peer-relay), [2026-12-25 WG/relay/TURN](grok-relay-and-userspace.md#wireguard-hub-peer-relay-and-turn).

## CNI and transport choices

- Default `bridge` + `host-local` (preserves pod IPs over tailnet); approve exact CIDRs via [grok-approve-pod-route.sh](../../scripts/grok-approve-pod-route.sh) (matches node name + tailnet IP). [CNI plugins](https://github.com/containernetworking/plugins)
- [EC2 peer relay](grok-relay-and-userspace.md#regional-ec2-peer-relay) keeps bridge CNI + E2E WG under local Headscale 0.29.8.
- NetworkPolicy: test Cilium native-routing isolated (Tailscale still routes remote pod CIDRs); image has BTF, BPF syscall, JIT, cgroup BPF (prereq only; no cross-node latency benefit shown). [Cilium native](https://docs.cilium.io/en/stable/network/concepts/routing/) · [Kernel reqs](https://docs.cilium.io/en/stable/operations/system_requirements/)
- k0s `kube-router` needs `ipset` (missing on Grok) → use custom bridge CNI. [k0s net](https://docs.k0sproject.io/stable/networking/)
