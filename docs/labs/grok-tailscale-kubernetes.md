# k0s over Tailscale on Grok VMs

Local Docker k0s controller + 2 preemptible Grok workers; `bridge`+`host-local` CNI; kernel Tailscale routes pod CIDRs between workers & local host.

Grok docs cite userspace Tailscale, but Ubuntu 24.04 workers (kernel 6.18.67) ran kernel-mode Tailscale (kernel TUN + host routing; `tailscaled` WireGuard; 1280 B MTU) w/ `/dev/net/tun` + `CAP_NET_ADMIN`. Post-image-change check: `ip tuntap show`, peer pod CIDRs in `ip route show table 52`, cross-node pod HTTP. [Grok VPN](https://docs.grok.com/build/agents-window/cloud-agent/vpn#tailscale) · [CNI perf](grok-cni-performance.md)

## Architecture

![k0s network diagram: local controller/gateway, direct UDP to workers, EC2 relay between workers, Headscale control, keepalive via Grok API.](../assets/diagrams/k0s-network.svg)

EC2 relay carries worker↔worker packets (public DERP fallback); direct host paths carry worker API, Konnectivity, operator→pod.

## Local access

Private kubeconfig on controller (keep API/datastore/PVs on controlled hosts):

```sh
kubectl --kubeconfig=.scratch/tailscale-lab/k0s.kubeconfig get nodes,pods -o wide
curl http://10.244.0.4:8080/
```

Pod IPs via `kubectl get pods -o wide`. Workloads (incl. CoreDNS) need preemptible `NoSchedule` toleration; `spec.api.extraArgs.enable-aggregator-routing: "true"` for metrics API. Verified: bidir cross-node pod HTTP, pod DNS, ClusterIP, direct host→pod HTTP, cross-worker NodePort, 2-replica hostname anti-affinity Deployment.

## Reproduce the network

1. Headscale 0.29.8 on control host (loopback, `100.64.0.0/10`; lab `100.103.44.0/24` + Tailscale 1.106.4), raw TCP forwarded to VMs via Tailcat (separate from WG pod traffic). Enroll via short-lived single-use keys over SSH stdin; workers: kernel TUN, `--accept-routes=true`, `--accept-dns=false`, `--snat-subnet-routes=false`.
2. k0s `network.provider: custom`, `network.podCIDR: 10.244.0.0/16`, `api.externalAddress` = controller tailnet IP (lab: API 26443, Konnectivity 28132), worker node IP = tailnet IP. Scope ACLs to k0s + worker traffic.
3. Install `bridge`, `host-local`, `loopback`, `portmap` in `/opt/cni/bin` (`/etc/cni/net.d`; `jq` pre-rerun to preserve config). From Node `spec.podCIDR`, run [grok-tailscale-cni.sh](../../scripts/grok-tailscale-cni.sh) as root (`k0s POD_CIDR TAILSCALE_BINARY SOCKET`; handles nft & legacy iptables when Docker sets legacy FORWARD=DROP); on controller run `scripts/grok-approve-pod-route.sh HEADSCALE_CONTAINER KUBECONFIG NODE` (matches name+tailnet IP, approves assigned CIDR only).

[grok-headscale-forward.sh](../../scripts/grok-headscale-forward.sh) health-checks loopback, restarts Tailcat after 3 failures, sets `TS_DEBUG_ALWAYS_USE_DERP=true` (control avoids tailnet it bootstraps; use upgrade-capable HTTPS for permanent endpoints). If `kubectl exec` says `No agent available` post-recovery, restart `daemonset/konnectivity-agent` in `kube-system`. IPv4 pod routing only; NetworkPolicy & auto-VM replacement out of scope. Persist transient systemd units (Tailcat/Tailscale/keepalive) + Docker control plane for reboot recovery.

## Keep Grok sessions active

[grok-keepalive.sh](../../scripts/grok-keepalive.sh) on control host w/ session IDs (`sortie status` /10m; overrides `SORTIE_KEEPALIVE_SECONDS`, `SORTIE_KEEPALIVE_BIN`). `status` sends follow-up when finished agent's profile runs (or profile-less), skipping running agents. Keep Grok creds on control host for recovery while guests pause. Idle probe: heartbeats stopped ~15m post-turn, resumed same boot on follow-up (no published timeout). [Lifecycle](https://docs.grok.com/build/agents-window/cloud-agent/security#what-data-is-stored-where-and-for-how-long) Monitor `journalctl --user -u sortie-grok-keepalive` & Node readiness separately. On permanent loss: remove stale Node + Headscale route, enroll replacement, approve pod CIDR.

## Preemptible workloads

Keep preemptible taints & stateless tolerating pods (batch VMs pull/upload HTTPS; persistent storage on durable workers). Unreachable-node eviction default 300 s (shortenable); PDBs don't stop involuntary loss; apply out-of-service taint only after confirming shutdown. [Taints](https://kubernetes.io/docs/concepts/scheduling-eviction/taint-and-toleration/) · [Disruptions](https://kubernetes.io/docs/concepts/workloads/pods/disruptions/) · [Shutdown](https://kubernetes.io/docs/concepts/cluster-administration/node-shutdown/)

## Tailscale options

Kernel Tailscale routes pod CIDRs (bridge CNI attaches pods); userspace proxies single services; Tailcat forwards Headscale TCP; k8s operator exposes API/Services. [Userspace](https://tailscale.com/kb/1112/userspace-networking) · [Tailcat](https://github.com/tailscale/tailcat) · [Operator](https://tailscale.com/docs/kubernetes-operator)
