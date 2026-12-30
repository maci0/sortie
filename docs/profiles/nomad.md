# Nomad workers

`sortie run -d nomad`: joins Linux x86_64 worker (req root/passwordless sudo). SHA-256-verified pinned client, runs as root; trailing args → agent.

## Managed server

![sortie run nomad uploads NOMAD_SERVERS over SSH; the worker's Nomad client registers on private TCP 4647 with the launcher's managed server, whose HTTP API stays on loopback.](../assets/diagrams/profiles-nomad.svg)

Linux/macOS (`amd64`/`arm64`), trusted private net. Auto-picks `tailscale0` IPv4; else `SORTIE_NOMAD_IP` in **local shell**. Workers must route to TCP 4647 ([tailnet rendezvous](../rendezvous/tailnet.md) alone insufficient). Plaintext/unauth RPC default ([TLS/ACLs](../nomad/security.md)); restrict `:4647` to trusted workers; HTTP/gossip loopback-only. Reserve `4646–4648` on trusted single-user host.

```sh
export SORTIE_NOMAD_IP=10.0.0.10
sortie run -d --name worker nomad
sortie logs worker --follow=false
curl -fsS http://127.0.0.1:4646/v1/nodes
```

First launch fetches SHA-256-verified Nomad `2.1.1`, starts detached single server, awaits leader pre-provision (shared concurrently). `sortie nomad start`: standalone/post-reboot (same IP). Loopback IPs: local tests only (separate client ports).

`sortie nomad status`; `sortie nomad logs` (`≤1 MiB`); `sortie nomad stop` (requires no saved managed workers, live clients, or unfinished jobs).

State (`binary`, `data`, latest log): `$XDG_STATE_HOME/sortie/nomad` (default `~/.local/state/sortie/nomad`); protect like jobs. Supervisor checks same 3 conditions (queued=unfinished; failed checks keep up), stops after `10m` idle (`SORTIE_NOMAD_IDLE=5m` pre-start overrides). Nomad may delay marking lost workers down; stopping a profile keeps its session.

`sortie drain worker`: drains by session ID metadata (needs 1 ready match; pre-metadata workers need restart). Returns during migration (no deadline); check `nomad node status` pre-`rm`.

## External servers and direct SSH

`NOMAD_SERVERS` in worker env selects external even under default `SORTIE_NOMAD_MODE=auto`; `SORTIE_NOMAD_MODE=external` requires it; `off` blocks Nomad (others unaffected).

```sh
printf '%s\n' 'NOMAD_SERVERS=10.0.0.10:4647,10.0.0.11:4647' > nomad.env
sortie run -d --env-file=nomad.env nomad
```

Opt env: `NOMAD_DATACENTER` (match server), `NOMAD_NODE_CLASS`, `NOMAD_NETWORK_INTERFACE`, `NODE_NAME`. Verify: `nomad node status`.

## Metrics and manager

Metrics: `http://127.0.0.1:4646/v1/metrics?format=prometheus` (`sortie port ID 14646:4646`, trusted host; no ACLs by default).

On-demand `sortie-manager` scheduling: [Long-running services](../fleet/README.md#long-running-services).
