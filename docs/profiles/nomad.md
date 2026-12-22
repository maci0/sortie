# Nomad workers

`sortie run -d nomad` joins a Linux x86_64 worker to a cluster. The worker needs root or passwordless sudo. Sortie verifies the pinned client archive with SHA-256 and starts the agent as root. Arguments after `nomad` go to the agent.

## Managed server

![sortie run nomad uploads NOMAD_SERVERS over SSH; the worker's Nomad client registers on private TCP 4647 with the managed server on the launcher, whose HTTP API stays on loopback.](../assets/diagrams/profiles-nomad.svg)

On Linux or macOS (amd64 or arm64), use a trusted private network. Sortie selects the local `tailscale0` IPv4 address when available. Otherwise set the server's private IPv4 address in the **local shell**. Workers must already have a private route to TCP 4647; [tailnet rendezvous](../rendezvous/tailnet.md) alone does not create it. By default RPC has no TLS or authentication ([managed TLS and ACLs](../nomad/security.md)), so restrict that port to trusted workers. HTTP and gossip stay on loopback. Reserve ports 4646–4648 and use a trusted single-user host.

```sh
export SORTIE_NOMAD_IP=10.0.0.10
sortie run -d --name worker nomad
sortie logs worker --follow=false
curl -fsS http://127.0.0.1:4646/v1/nodes
```

Replace the example address with your own. The first managed launch downloads and verifies Nomad 2.1.1, starts a detached single server and waits for a leader before provisioning. Concurrent launches share it. Use `sortie nomad start` to start it separately or restore it after a reboot, keeping the same address. A loopback IP works only for local tests with separate client ports.

Use `sortie nomad status` to check the server and `sortie nomad logs` for up to 1 MiB of its latest log. `sortie nomad stop` shuts down the owned server once there are no saved managed worker sessions, live clients or unfinished jobs.

The server keeps its binary, data and latest startup log in `$XDG_STATE_HOME/sortie/nomad` (default `~/.local/state/sortie/nomad`). Protect this directory like the jobs it contains. The supervisor checks the same three conditions, counting queued jobs as unfinished. Failed checks keep the server running. Once all three clear, it waits ten minutes before shutdown. Set `SORTIE_NOMAD_IDLE=5m` before startup to change the delay. Nomad may take time to mark a lost worker down. Stopping a profile keeps its session.

Run `sortie drain worker` to request a graceful drain of a managed worker. Sortie matches the session ID in the registered node metadata and requires exactly one ready match. Workers launched before the profile added session metadata need a profile restart before this command can identify them. The request returns while allocations migrate, with no forced deadline. Wait for the drain to finish in `nomad node status` before running `sortie rm worker`.

## External servers and direct SSH

Passing `NOMAD_SERVERS` in a worker env file selects external servers even in the default `SORTIE_NOMAD_MODE=auto` mode. Set `SORTIE_NOMAD_MODE=external` locally to require them. Set it to `off` to reject Nomad launches. Other profiles work independently.

```sh
printf '%s\n' 'NOMAD_SERVERS=10.0.0.10:4647,10.0.0.11:4647' > nomad.env
sortie run -d --env-file=nomad.env nomad
```

Optional worker env keys are `NOMAD_DATACENTER`, `NOMAD_NODE_CLASS`, `NOMAD_NETWORK_INTERFACE` and `NODE_NAME`. Match the server datacenter for job placement. Check registration with `nomad node status`.

## Metrics and manager

Query `http://127.0.0.1:4646/v1/metrics?format=prometheus` on the client for node and allocation telemetry. Use `sortie port ID 14646:4646` for a local tunnel on a trusted host. By default the API has no ACLs.

For sortie-manager, use the same user, Sortie binary, state directory and address. Add `"managed": true` and `"port": 4646` to its private Nomad catalog. Submitting a job can start the server. The manager displays allocation CPU and resident memory alongside SSH-based host disk I/O.
