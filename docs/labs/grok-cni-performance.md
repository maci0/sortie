# Grok k0s network performance

The k0s setup uses standard bridge and host-local CNI plugins, with kernel Tailscale routes for the pod networks. The Kubernetes API and Headscale run locally; cross-worker packets take the worker-to-worker Tailscale path. See the [setup and diagram](grok-tailscale-kubernetes.md), and [Grok VM location and userspace networking](grok-relay-and-userspace.md) for relay placement, Tailcat, and ZeroTier trials.

## Can the data path be relay-free?

The tested Grok workers passed UDP STUN, but mappings varied by destination, none reported a port mapping, and none had working internet IPv6. Private addresses repeat across guests. Direct UDP tests received 0 of 299 probes each way, and kernel WireGuard never handshook. Direct WireGuard needs at least one side to offer a reachable endpoint; none of these managed workers did. [Tailscale NAT traversal](https://tailscale.com/blog/how-nat-traversal-works)

Grok states it offers no VPC peering or customer-facing Google Private Service Connect. Its enterprise PrivateLink integration reaches supported private Git, registry, and webhook services over HTTPS and, as documented, excludes SSH, custom ports, and IPv6-only endpoint services. Desktop forwarding proxies agent traffic to the local client. None of these gives two managed workers a common routable subnet or an inbound UDP endpoint. [Enterprise network configuration](https://docs.grok.com/build/agents-window/enterprise/network-configuration#private-connectivity) · [Private connectivity](https://docs.grok.com/build/agents-window/cloud-agent/private-connectivity) · [Port forwarding](https://docs.grok.com/build/agents-window/cloud-agent/setup#preview-the-running-app)

For relay-free traffic across VMs, put self-hosted workers in one private VPC or LAN with distinct reachable IPs and route the pod CIDRs natively; the Kubernetes control plane can stay local. That compute comes from infrastructure you operate, which can include spot VMs. Within the managed pool, colocate latency-sensitive pods with hostname pod affinity when their failure and capacity requirements allow. [Managed versus self-hosted](https://docs.grok.com/build/agents-window/cloud-agent/self-hosted/choose-runtime) · [Kubernetes pod affinity](https://kubernetes.io/docs/concepts/scheduling-eviction/assign-pod-node/#inter-pod-affinity-and-anti-affinity)

Same-worker pod traffic averaged **0.045 ms** on k0s and sustained the benchmark's deliberate **2 Gbps** cap in all three runs, so 2 Gbps is a capacity lower bound.

## Same workers, node versus pod

Measured 2026-12-09 with the same Alpine image on the host and pod networks. Each row has 12 ICMP probes and five single-stream TCP iperf3 runs per direction (one warmup second skipped, four seconds measured). Rates are receiver-side Mbps. All ping samples returned.

| Path | Mean RTT A to B / B to A | Median TCP | TCP range |
| --- | ---: | ---: | ---: |
| Node IP | 15.18 / 15.41 ms | 22.82 Mbps | 22.72–22.95 Mbps |
| Pod IP | 15.23 / 15.44 ms | 22.80 Mbps | 22.80–22.90 Mbps |

No pod-network RTT penalty was resolved: mean pod RTT was within 0.06 ms of node RTT in both directions. The near-identical TCP rates are consistent with a bottleneck on the shared path; Tailscale documents that public DERP relays limit throughput. [Tailscale performance diagnostics](https://tailscale.com/docs/reference/troubleshooting/poor-performance-tailnet)

On k0s, four parallel streams gave a median aggregate 22.51 Mbps across three runs. UDP offered at 10 and 22 Mbps arrived at about 10 and 22 Mbps, and at 23.17 Mbps when 30 Mbps was offered. IPv4 ICMP packets with DF set passed at 1280 bytes and failed at 1281; match the pod MTU to the Tailscale interface.

## Regional relay comparison

Same k0s workers; a temporary Tailscale preference test confirmed the relay in both directions before each run. Each row has 12 pod pings and three TCP runs per direction.

| Confirmed region | Mean pod RTT A to B / B to A | Median TCP |
| --- | ---: | ---: |
| Ashburn | **8.58 / 10.55 ms** | 22.89 Mbps |
| New York | **16.07 / 16.07 ms** | 22.80 Mbps |

Ashburn shortened the public DERP path; both regions delivered about 23 Mbps. The [EC2 peer relay results](grok-relay-and-userspace.md#regional-ec2-peer-relay) measure the active UDP alternative.

## CNI and transport choices

- Keep bridge and host-local as the default: they satisfy the CNI contract and preserve pod IPs across the routed tailnet. Approve the exact Kubernetes-assigned CIDR with [the host-side route helper](../../scripts/grok-approve-pod-route.sh), which matches the Kubernetes node name and tailnet IP before changing Headscale. [CNI plugins](https://github.com/containernetworking/plugins)
- The [regional EC2 peer relay](grok-relay-and-userspace.md#regional-ec2-peer-relay) preserves the bridge CNI and the end-to-end WireGuard session. Headscale 0.29.8 stays on the local controller and grants relay access to the Grok workers.
- For network policy, test Cilium in native-routing mode on an isolated cluster, keeping Tailscale responsible for remote pod CIDRs. The tested image exposed kernel BTF and enabled BPF syscall, JIT and cgroup BPF; this is a prerequisite check only. The current CNI and relay rate give no evidence that Cilium would improve cross-node latency. [Cilium native routing](https://docs.cilium.io/en/stable/network/concepts/routing/) · [Kernel requirements](https://docs.cilium.io/en/stable/operations/system_requirements/)
- k0s kube-router requires ipset, which the tested Grok workers lack; use the custom bridge CNI on these images. [k0s networking](https://docs.k0sproject.io/stable/networking/)
