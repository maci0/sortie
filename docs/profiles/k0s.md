# k0s Kubernetes worker

![Install the worker token over SSH and register the k0s node with the Kubernetes controller.](../assets/diagrams/profiles-k0s.svg)

Use one Linux x86_64 worker per host, with root or passwordless sudo and a network path to the controller. Generate a worker token on the controller.

```sh
k0s token create --role=worker
```

On the launcher, save `K0S_TOKEN=VALUE` in `k0s.env` (mode 600).

```sh
sortie run -d --env-file=k0s.env k0s
```

Sortie checks for the token before provisioning and uploads it over SSH. The profile installs a pinned, SHA-256-verified k0s binary, writes the token to a mode-600 file and runs `k0s worker` under a host lock. Arguments after `k0s` go to the worker. Its data and kubelet directories are separate from the default installation’s. `sortie rm` stops the worker, then runs `k0s reset` on those directories, which stops its pod containers; iptables rules kube-proxy wrote stay until the next reboot.

Set `NODE_IP` (comma-separated for dual stack), `NODE_NAME` (lowercase DNS name), `NODE_LABELS` or `NODE_TAINTS` in the env file to configure registration. Use `sortie logs ID` for startup errors and `kubectl get nodes` against the controller to check readiness. The cluster supplies the CNI. [Networking on Grok](../labs/grok-tailscale-kubernetes.md)

Drain workloads through the cluster before removing a worker. Check node registration again after cleanup. A [cloud rendezvous](../rendezvous/README.md) supplies only the SSH address, not the controller route or pod networking.
