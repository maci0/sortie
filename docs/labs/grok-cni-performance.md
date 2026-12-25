# Grok k0s network performance

k0s uses standard `bridge` + `host-local` CNI plugins with kernel Tailscale pod routes. Kubernetes API and Headscale run locally; cross-worker traffic uses worker-to-worker Tailscale. See [setup and diagram](grok-tailscale-kubernetes.md) and [VM location and userspace networking](grok-relay-and-userspace.md).

## Can the data path be relay-free?

Tested Grok workers passed UDP STUN with destination-dependent mappings, no port mapping, no working internet IPv6, and duplicate private IPs; direct UDP got 0/299 probes each way and kernel WireGuard never handshook (needs a reachable endpoint on ≥1 side). [Tailscale NAT traversal](https://tailscale.com/blog/how-nat-traversal-works)

Grok offers no VPC peering or customer-facing Google Private Service Connect; enterprise PrivateLink covers only HTTPS Git/registry/webhook services (no SSH, custom ports, or IPv6-only endpoints), and desktop forwarding proxies to the local client — none provide a shared routable subnet or inbound UDP endpoint. [Enterprise network configuration](https://docs.grok.com/build/agents-window/enterprise/network-configuration#private-connectivity) · [Private connectivity](https://docs.grok.com/build/agents-window/cloud-agent/private-connectivity) · [Port forwarding](https://docs.grok.com/build/agents-window/cloud-agent/setup#preview-the-running-app)

For relay-free cross-VM traffic, run self-hosted workers (e.g. spot VMs) in one private VPC/LAN with native pod CIDR routing (control plane can stay local). Within managed pools, colocate latency-sensitive pods via hostname pod affinity where failure/capacity rules allow. [Managed versus self-hosted](https://docs.grok.com/build/agents-window/cloud-agent/self-hosted/choose-runtime) · [Kubernetes pod affinity](https://kubernetes.io/docs/concepts/scheduling-eviction/assign-pod-node/#inter-pod-affinity-and-anti-affinity)

Same-worker k0s pod traffic averaged **0.045 ms** and saturated the benchmark's **2 Gbps** cap in all 3 runs (lower bound).

## Same workers, node versus pod

Measured 2026-12-09 (same Alpine image on host/pod networks; 12 ICMP probes + five 4s single-stream TCP iperf3 runs/direction after 1s warmup; receiver Mbps; 0% ping loss):

| Path | Mean RTT A to B / B to A | Median TCP | TCP range |
| --- | ---: | ---: | ---: |
| Node IP | 15.18 / 15.41 ms | 22.82 Mbps | 22.72–22.95 Mbps |
| Pod IP | 15.23 / 15.44 ms | 22.80 Mbps | 22.80–22.90 Mbps |

Pod RTT was within 0.06 ms of node RTT; identical ~22.8 Mbps rates reflect public DERP throttling. [Tailscale performance diagnostics](https://tailscale.com/docs/reference/troubleshooting/poor-performance-tailnet)

On k0s: 4 parallel streams yielded 22.51 Mbps median aggregate (3 runs); UDP offered at 10/22/30 Mbps delivered ~10/~22/23.17 Mbps. IPv4 DF ICMP passed at 1280 bytes and failed at 1281 — match pod MTU to Tailscale.

## Regional relay comparison

Same k0s workers; temporary preference test confirmed relay both ways before each run (12 pod pings + 3 TCP runs/direction):

| Confirmed region | Mean pod RTT A to B / B to A | Median TCP |
| --- | ---: | ---: |
| Ashburn | **8.58 / 10.55 ms** | 22.89 Mbps |
| New York | **16.07 / 16.07 ms** | 22.80 Mbps |

Ashburn halved public DERP RTT; both capped near 23 Mbps. See [EC2 peer relay](grok-relay-and-userspace.md#regional-ec2-peer-relay) for the active UDP alternative.

## CNI and transport choices

- Keep `bridge` + `host-local` as default (preserves pod IPs over routed tailnet); approve exact Kubernetes CIDRs via [scripts/grok-approve-pod-route.sh](../../scripts/grok-approve-pod-route.sh) (matches node name + tailnet IP). [CNI plugins](https://github.com/containernetworking/plugins)
- [Regional EC2 peer relay](grok-relay-and-userspace.md#regional-ec2-peer-relay) preserves bridge CNI and end-to-end WireGuard under local Headscale 0.29.8.
- For NetworkPolicy, test Cilium native-routing on an isolated cluster (Tailscale still routes remote pod CIDRs). Tested image exposed kernel BTF, BPF syscall, JIT, and cgroup BPF (prerequisite check only; no evidence Cilium lowers cross-node latency). [Cilium native routing](https://docs.cilium.io/en/stable/network/concepts/routing/) · [Kernel requirements](https://docs.cilium.io/en/stable/operations/system_requirements/)
- k0s `kube-router` needs `ipset`, missing on tested Grok workers; use custom bridge CNI. [k0s networking](https://docs.k0sproject.io/stable/networking/)
