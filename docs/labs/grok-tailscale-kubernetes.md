# k0s over Tailscale on Grok VMs

A local Docker container runs the k0s controller for two preemptible Grok workers. Standard bridge and host-local CNI plugins attach pods on each worker; kernel Tailscale carries the pod CIDRs between workers and to the local host.

Grok documents userspace Tailscale, but tested Ubuntu 24.04 workers (kernel 6.18.67) also ran kernel-mode Tailscale (kernel TUN + host routing; `tailscaled` handles WireGuard; 1280-byte MTU) given `/dev/net/tun` and `CAP_NET_ADMIN`. After VM image changes, verify `ip tuntap show`, peer pod CIDRs in `ip route show table 52`, and cross-node pod HTTP. [Grok VPN setup](https://docs.grok.com/build/agents-window/cloud-agent/vpn#tailscale)

Paired node and pod benchmarks and regional relay trials: [Grok CNI performance](grok-cni-performance.md).

## Architecture

![Local clients use the k0s controller and Tailscale gateway. Workers connect directly to the gateway over UDP, exchange encrypted traffic via an EC2 relay and use Headscale for control. Keepalive calls the Grok session API.](../assets/diagrams/k0s-network.svg)

The EC2 relay carries worker-to-worker packets. Public DERP handles fallback if the peer relay is unavailable. Direct host paths carry worker API traffic, Konnectivity traffic and operator access to pods.

## Local access

The API is reachable through the private kubeconfig on the controller. Keep the API, datastore, and persistent volumes on hosts you control.

```sh
kubectl --kubeconfig=.scratch/tailscale-lab/k0s.kubeconfig get nodes,pods -o wide
curl http://10.244.0.4:8080/
```

Read current pod IPs via `kubectl get pods -o wide`. Workloads need a toleration for the preemptible `NoSchedule` taint (including CoreDNS); set `spec.api.extraArgs.enable-aggregator-routing: "true"` for metrics API. Verified: bidirectional cross-node pod HTTP, pod DNS, ClusterIP, direct host→pod HTTP, cross-worker NodePort, and 2-replica hostname anti-affinity Deployment.

## Reproduce the network

1. Run Headscale 0.29.8 on control host (loopback-bound, private `100.64.0.0/10` range — lab uses `100.103.44.0/24` + Tailscale 1.106.4), forwarding its raw TCP port to each VM via Tailcat (separate from WireGuard pod traffic). Enroll host/VMs via short-lived single-use keys over SSH stdin; workers use kernel TUN with `--accept-routes=true`, `--accept-dns=false`, `--snat-subnet-routes=false`.
2. Configure k0s `network.provider: custom`, `network.podCIDR: 10.244.0.0/16`, `api.externalAddress` = controller tailnet IP (lab ports: API 26443, Konnectivity 28132), and each worker's node IP = its tailnet IP. Scope ACLs to k0s endpoints and worker traffic.
3. Install `bridge`, `host-local`, `loopback`, `portmap` in `/opt/cni/bin` (`/etc/cni/net.d`; install `jq` before reruns to preserve config). From Node `spec.podCIDR`, run [scripts/grok-tailscale-cni.sh](../../scripts/grok-tailscale-cni.sh) as root (`k0s POD_CIDR TAILSCALE_BINARY SOCKET`; handles nft and legacy iptables when Docker sets legacy FORWARD=DROP), then on controller run `scripts/grok-approve-pod-route.sh HEADSCALE_CONTAINER KUBECONFIG NODE` (matches name + tailnet IP, approves only assigned CIDR).

[scripts/grok-headscale-forward.sh](../../scripts/grok-headscale-forward.sh) health-checks loopback, restarts Tailcat after 3 failures, and sets `TS_DEBUG_ALWAYS_USE_DERP=true` so control avoids depending on the tailnet it bootstraps (serve Headscale over upgrade-capable HTTPS for permanent endpoints). If `kubectl exec` reports `No agent available` after route recovery, restart `daemonset/konnectivity-agent` in `kube-system`.

IPv4 pod routing only; NetworkPolicy and auto-VM replacement out of scope. Local Tailcat/Tailscale/keepalive units are transient systemd units — persist them and Docker control plane for reboot recovery.

## Keep Grok sessions active

Run [scripts/grok-keepalive.sh](../../scripts/grok-keepalive.sh) on the control host with Grok session IDs (`sortie status` every 10m; override via `SORTIE_KEEPALIVE_SECONDS`, `SORTIE_KEEPALIVE_BIN`).

`status` sends a follow-up when a finished agent's profile still runs (or profile-less), skipping running agents. Keep Grok credentials on the control host for recovery while guests pause. In one idle probe, heartbeats stopped ~15m after turn end and resumed on the same boot after follow-up (no published idle timeout). [Grok runtime lifecycle](https://docs.grok.com/build/agents-window/cloud-agent/security#what-data-is-stored-where-and-for-how-long)

Monitor `journalctl --user -u sortie-grok-keepalive` and Node readiness separately. On permanent VM loss, remove stale Node + Headscale route, enroll a fresh replacement, and approve its pod CIDR.

## Preemptible workloads

Keep preemptible taints and stateless tolerating pods (batch VMs can pull over HTTPS and upload results; keep persistent storage on durable workers). Kubernetes evicts pods from unreachable nodes after 300s default (shorten toleration if desired); PodDisruptionBudgets cannot prevent involuntary loss; apply out-of-service taint only after confirming shutdown. [Taints and tolerations](https://kubernetes.io/docs/concepts/scheduling-eviction/taint-and-toleration/) · [Disruptions](https://kubernetes.io/docs/concepts/workloads/pods/disruptions/) · [Node shutdown](https://kubernetes.io/docs/concepts/cluster-administration/node-shutdown/)

## Tailscale options

Kernel Tailscale routes pod CIDRs (bridge CNI attaches pods); userspace Tailscale proxies individual services; Tailcat forwards Headscale TCP; Tailscale Kubernetes operator exposes API/Services. [Userspace Tailscale](https://tailscale.com/kb/1112/userspace-networking) · [Tailcat](https://github.com/tailscale/tailcat) · [Kubernetes operator](https://tailscale.com/docs/kubernetes-operator)
