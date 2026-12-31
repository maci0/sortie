# k0s Kubernetes worker

![Install the worker token over SSH and register the k0s node with the Kubernetes controller.](../assets/diagrams/profiles-k0s.svg)

1 Linux x86_64 worker/host; req root/passwordless sudo + controller route. Controller token:

```sh
k0s token create --role=worker
```

Save `K0S_TOKEN=VALUE` in `k0s.env` (mode 600):

```sh
sortie run -d --env-file=k0s.env k0s
```

Checks token pre-provision, uploads via SSH. Installs SHA-256-pinned `k0s`, writes mode-600 token file, runs `k0s worker` under host lock. Trailing args → `k0s worker`. Isolated data/kubelet dirs; `sortie rm` stops worker + runs `k0s reset` on them (stops pods; kube-proxy iptables persist until reboot).

Opt env: `NODE_IP` (comma dual-stack; a Compose [`relay`](relay.md#compose) block sets it if unset), `NODE_NAME` (lowercase DNS), `NODE_LABELS`, `NODE_TAINTS`. Check: `sortie logs ID`, `kubectl get nodes`. Cluster supplies CNI. [Grok networking](../labs/grok-tailscale-kubernetes.md)

Drain via cluster pre-`rm`; recheck nodes post-cleanup. [Cloud rendezvous](../rendezvous/README.md) gives SSH address only (no controller route/pod net).
