# Nomad workers

`sortie run -d nomad` joins a Linux x86_64 worker to a cluster. The worker needs root or passwordless sudo. Sortie verifies the pinned client archive with SHA-256 and starts the agent as root. Arguments after `nomad` go to the agent.

## Managed server

![sortie run nomad uploads NOMAD_SERVERS over SSH; the worker's Nomad client registers on private TCP 4647 with the managed server on the launcher, whose HTTP API stays on loopback.](../assets/diagrams/profiles-nomad.svg)

On Linux or macOS (amd64/arm64), use a trusted private network. Sortie picks local `tailscale0` IPv4 if present; otherwise set `SORTIE_NOMAD_IP` in the **local shell**. Workers must already have a private route to TCP 4647 ([tailnet rendezvous](../rendezvous/tailnet.md) alone does not provide it). RPC is plaintext/unauthenticated by default ([TLS and ACLs](../nomad/security.md)), so restrict port 4647 to trusted workers; HTTP and gossip stay on loopback. Reserve ports 4646–4648 on a trusted single-user host.

```sh
export SORTIE_NOMAD_IP=10.0.0.10
sortie run -d --name worker nomad
sortie logs worker --follow=false
curl -fsS http://127.0.0.1:4646/v1/nodes
```

The first managed launch downloads SHA-256-verified Nomad 2.1.1, starts a detached single server, and waits for a leader before provisioning (concurrent launches share it). Use `sortie nomad start` standalone or after reboot with the same address. Loopback IPs work only for local tests with separate client ports.

`sortie nomad status` checks the server; `sortie nomad logs` shows ≤1 MiB of its latest log; `sortie nomad stop` shuts it down once no saved managed worker sessions, live clients, or unfinished jobs remain.

State (`binary`, `data`, latest startup log) lives in `$XDG_STATE_HOME/sortie/nomad` (default `~/.local/state/sortie/nomad`) — protect it like its jobs. The supervisor checks the same three conditions (counting queued jobs as unfinished; failed checks keep it up) and shuts down after 10 minutes idle (`SORTIE_NOMAD_IDLE=5m` before startup overrides). Nomad may delay marking lost workers down; stopping a profile keeps its session.

`sortie drain worker` gracefully drains a managed worker by matching its session ID in node metadata (requires exactly one ready match; pre-metadata workers need a profile restart first). Returns while allocations migrate with no forced deadline — wait in `nomad node status` before `sortie rm worker`.

## External servers and direct SSH

Setting `NOMAD_SERVERS` in a worker env file selects external servers even under default `SORTIE_NOMAD_MODE=auto`; `SORTIE_NOMAD_MODE=external` requires them, and `off` rejects Nomad launches (other profiles unaffected).

```sh
printf '%s\n' 'NOMAD_SERVERS=10.0.0.10:4647,10.0.0.11:4647' > nomad.env
sortie run -d --env-file=nomad.env nomad
```

Optional worker env keys: `NOMAD_DATACENTER` (match server datacenter), `NOMAD_NODE_CLASS`, `NOMAD_NETWORK_INTERFACE`, `NODE_NAME`. Check registration via `nomad node status`.

## Metrics and manager

Client metrics: `http://127.0.0.1:4646/v1/metrics?format=prometheus` (`sortie port ID 14646:4646` on a trusted host; no ACLs by default).

For sortie-manager, match user, Sortie binary, state dir, and address, and add `"managed": true` and `"port": 4646` to its private Nomad catalog. Job submission can wake the server; manager shows allocation CPU/RSS alongside SSH host disk I/O.
