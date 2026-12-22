# k0s over Tailscale on Grok VMs

A local Docker container runs the k0s controller for two preemptible Grok workers. Standard bridge and host-local CNI plugins attach pods on each worker; kernel Tailscale carries the pod CIDRs between workers and to the local host.

Grok documents userspace Tailscale for managed agents. The tested k0s workers on Ubuntu 24.04 with kernel 6.18.67 also ran kernel-mode Tailscale with a 1280-byte MTU, and routed pod CIDRs through that interface. Kernel mode here means the kernel TUN interface and host routing; `tailscaled` still handles WireGuard encryption. This depends on the guest exposing `/dev/net/tun` and granting `CAP_NET_ADMIN` to the process that starts `tailscaled` with a kernel TUN. After a VM image change, check `ip tuntap show`, confirm the peer pod CIDRs appear in `ip route show table 52`, and run a cross-node pod request. [Grok VPN setup](https://docs.grok.com/build/agents-window/cloud-agent/vpn#tailscale)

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

The curl target is a lab test pod. Read current pod IPs with `kubectl get pods -o wide`. Give workloads a toleration for the workers' preemptible `NoSchedule` taint. k0s passed bidirectional cross-node pod HTTP, pod DNS, ClusterIP HTTP, direct pod HTTP from this host, and NodePort HTTP through the other worker. A two-replica Deployment with required hostname anti-affinity scheduled one running container on each worker. CoreDNS requires a worker toleration. Enable `enable-aggregator-routing: "true"` under `spec.api.extraArgs` for the metrics API.

## Reproduce the network

1. Run Headscale on the control host with a private address range inside `100.64.0.0/10`. This setup uses `100.103.44.0/24`, Headscale 0.29.8, and Tailscale 1.106.4. Bind Headscale to loopback and use Tailcat to forward that single raw TCP port on each VM. Headscale control traffic is separate from WireGuard pod traffic. Enroll the host and each VM with short-lived, single-use keys delivered through SSH stdin. Give each worker a kernel TUN interface with its tailnet address, `--accept-routes=true`, and `--accept-dns=false`. Workers also set `--snat-subnet-routes=false`.
2. Set k0s `network.provider: custom`, `network.podCIDR: 10.244.0.0/16`, and `api.externalAddress` to the controller tailnet IP. The lab uses API port 26443 and Konnectivity agent port 28132. Set each worker's node IP to its unique tailnet IP. Scope access to the k0s endpoints and worker traffic.
3. Install the standard `bridge`, `host-local`, `loopback`, and `portmap` CNI binaries in `/opt/cni/bin`. k0s reads `/etc/cni/net.d`. Install `jq` before rerunning setup on an existing worker so the script can reuse its CNI config. Get the assigned `spec.podCIDR` from the Node and run [the CNI setup script](../../scripts/grok-tailscale-cni.sh) as root on that worker with `k0s POD_CIDR TAILSCALE_BINARY SOCKET`. On the controller, run `scripts/grok-approve-pod-route.sh HEADSCALE_CONTAINER KUBECONFIG NODE`. It matches the node's tailnet name and IP and approves only its assigned CIDR. The worker script handles both nft and legacy iptables when the guest's Docker firewall sets legacy forwarding to DROP.

The [Headscale TCP forward](../../scripts/grok-headscale-forward.sh) checks the loopback health endpoint and restarts Tailcat after three failures. It sets Tailcat's `TS_DEBUG_ALWAYS_USE_DERP=true` so these control connections cannot depend on the tailnet they bootstrapped; pod traffic uses normal kernel Tailscale path selection. For a permanent control endpoint, serve Headscale over HTTPS through a transport that supports its protocol upgrade.

If `kubectl exec` reports `No agent available` after the routes recover, restart `daemonset/konnectivity-agent` in `kube-system` and wait for its pods to reconnect.

Pod routing is IPv4. Kubernetes NetworkPolicy enforcement and automatic VM replacement are outside this lab. The local Tailcat, Tailscale, and keepalive services are transient systemd units: persist them and the Docker control plane before relying on recovery after a control-host reboot.

## Keep Grok sessions active

Run [the keepalive script](../../scripts/grok-keepalive.sh) on the control host with the Grok session IDs. It runs `sortie status` every 10 minutes by default. Set `SORTIE_KEEPALIVE_SECONDS` to change the interval or `SORTIE_KEEPALIVE_BIN` to use the launcher that owns an existing session.

`status` sends a follow-up when the agent has finished while the session's profile still runs, or the session runs no profile, and skips it while the agent is running. Keep the Grok credential on the control host so recovery can continue while the guest is paused. In one idle probe, outbound heartbeats stopped about 15 minutes after the turn ended and resumed on the same boot after a follow-up. Grok publishes no idle timeout. [Grok runtime lifecycle](https://docs.grok.com/build/agents-window/cloud-agent/security#what-data-is-stored-where-and-for-how-long)

Check `journalctl --user -u sortie-grok-keepalive` and Kubernetes Node readiness separately. On permanent VM loss, remove the stale Kubernetes Node and Headscale route, then enroll a replacement with a fresh node identity and approve its pod CIDR.

## Preemptible workloads

Keep the preemptible worker taint and schedule stateless pods that tolerate it. For batch work, a VM can pull jobs over HTTPS and upload results. Keep persistent storage on durable workers.

Kubernetes evicts pods from an unreachable node after 300 seconds by default; set a shorter toleration for replaceable workloads as needed. A PodDisruptionBudget cannot prevent involuntary VM loss. Apply the out-of-service taint only after confirming the worker is shut down. [Taints and tolerations](https://kubernetes.io/docs/concepts/scheduling-eviction/taint-and-toleration/) · [Disruptions](https://kubernetes.io/docs/concepts/workloads/pods/disruptions/) · [Node shutdown](https://kubernetes.io/docs/concepts/cluster-administration/node-shutdown/)

## Tailscale options

Kernel Tailscale carries the pod routes; the bridge CNI attaches pods to the routed network. Userspace Tailscale gives individual services proxy access to a private API or queue. Tailcat forwards the Headscale TCP port; the Tailscale Kubernetes operator can expose the API or Services. [Userspace Tailscale](https://tailscale.com/kb/1112/userspace-networking) · [Tailcat](https://github.com/tailscale/tailcat) · [Kubernetes operator](https://tailscale.com/docs/kubernetes-operator)
