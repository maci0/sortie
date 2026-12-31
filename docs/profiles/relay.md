# Relay

Two machines behind strict NAT, such as two Grok VMs, cannot reach each other directly. The relay is a machine with a public UDP port that forwards packets between them.

## WireGuard hub

Install the [EC2 provider](../backend/ec2.md) first, or use any Linux server with a public address. Then start the relay, start the workers and connect them:

```sh
sortie run --backend=provider --provider=ec2 --provider-opt=max-lifetime=8h -d --name relay relay
sortie run -d --name worker-a shell
sortie run -d --name worker-b shell
scripts/relay-join.sh relay worker-a worker-b
```

The script needs bash 5 on the launcher (stock macOS has 3.2). It waits until the relay is ready, connects up to eight workers at a time and prints each address:

```text
worker-a	10.77.0.2
worker-b	10.77.0.3
```

Workers use the kernel's WireGuard and run no extra daemon. The script installs `wireguard-tools` and `iproute2` with apt where they are missing, and `wireguard-go` only on a kernel without WireGuard.

Run the script again after adding, rebooting or replacing a worker. A session name keeps its address, so a replacement launched under the same name takes over the old one. Stopping or restarting the relay needs no new join: `sortie restart relay` keeps its key and its workers. A new relay session is a new hub, so join every worker again.

Start a workload that needs the network address, such as [k0s](k0s.md) with `NODE_IP`, after the join.

## Compose

A top-level `relay` block starts the relay with a [Compose project](../fleet/README.md) and connects every service to it:

```yaml
relay:
  provider: ec2
  provider_opts:
    max-lifetime: 8h
services:
  worker:
    profile: ./worker.sh
    profile_name: worker
    replicas: 2
```

The block takes either `provider`, with optional `provider_opts`, or `host` for a server you reach over SSH. `env_file` holds the [settings](#settings) below. WireGuard mode only.

- `compose up` starts the relay first, and no worker if that fails. Each worker joins before its setup scripts and workload start.
- The workload gets its address as `SORTIE_RELAY_ADDRESS`. [k0s](k0s.md) also gets it as `NODE_IP`, unless the env file sets one.
- An address belongs to the replica: a replacement takes it over. During a [rolling update](../fleet/rolling.md) the old worker loses the network as soon as its replacement joins.
- `scale`, `reconcile` and `rolling-update` refuse to launch workers while the relay is not running.
- `wait` skips the relay, and `restart` includes it only by name. `down` removes it last, and keeps it if a worker could not be removed.

The relay is a session named `relay` and counts toward `max_sessions`. If it is gone, for example after its `max-lifetime`, run `sortie rm relay` and `sortie compose up`, then connect the workers that were already running with `scripts/relay-join.sh`.

## Size

The default `t4g.micro` suits control traffic and short transfers. For sustained traffic set `instance-type=c8gn.medium`: it carried 1 Gbps for four minutes, against about 120 Mbps on `t4g.micro`. Traffic costs more than the instance at such rates. [Measurements and costs](../labs/grok-relay-and-userspace.md#wireguard-hub-peer-relay-and-turn)

## Settings

Put these in the env file. All are optional.

| Name | Default | Meaning |
| --- | --- | --- |
| `RELAY_MODE` | `wg` | `wg`, or `peer-relay` for [Tailscale](#tailscale-peer-relay) |
| `RELAY_PORT` | `40000` | UDP port. It must match the provider's `udp-port`. Grok VMs got no answers from UDP 443 |
| `RELAY_ENDPOINT` | read from EC2 | Public IPv4 address of the relay. Required outside EC2 |
| `RELAY_SUBNET` | `10.77.0.0/24` | `wg` only. Private /24 for up to 253 workers. It must be unused on every worker |
| `RELAY_MTU` | `1420` | `wg` only. 1280 to 1440. Lower it if large transfers stall while pings work |

## Security

- The hub decrypts what it forwards. Use a machine you control, or peer-relay mode, where the relay sees only ciphertext.
- Each worker's private key is made on the worker, under `/run`, and never leaves it. Only public keys pass through the launcher.
- Workers can reach every port of each other through the network. They can ping the relay but not reach its services or its other networks.
- Removing a worker does not revoke its key. Access ends when the relay is removed.

## Tailscale peer relay

Use this mode for machines that already run Tailscale. Workers need no join script. Put the settings in a private env file:

```text
RELAY_MODE=peer-relay
TS_AUTHKEY=...
TS_LOGIN_SERVER=https://headscale.example.com
```

`TS_LOGIN_SERVER` is for Headscale only. Use a tagged, ephemeral auth key, and grant the workers the relay capability in your tailnet policy:

```json
{"src": ["tag:worker"], "dst": ["tag:relay"], "app": {"tailscale.com/cap/relay": []}}
```

`tailscale ping WORKER` on another worker reports `peer-relay` when the relay is in use. [Tailscale Peer Relays](https://tailscale.com/docs/features/peer-relay)

## Remove

`sortie rm relay` ends the network and, with the EC2 provider, deletes the instance. Workers keep an unused `sortie0` interface until they are removed.
