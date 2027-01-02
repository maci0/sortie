# iroh P2P QUIC experiments on Grok VMs

Measured 2027-01-02 with `iroh 1.7.0` and `iroh-relay 1.7.0` (pure-Rust QUIC over `noq`, `tls-ring`, `portmapper` enabled, static `x86_64-unknown-linux-musl` binaries) across two disposable Grok VMs (`6.12.120+`, `us-east-1`, unprivileged `uid=1000`, `CapEff=0`) and a local host (`SIN` egress, symmetric NAT with router UPnP/NAT-PMP/PCP). Compared against `tailcat 0.8.0` and earlier measurements in [Grok VM location and userspace networking](grok-relay-and-userspace.md).

Methodology: RTT is median of 20 1-byte bidirectional QUIC stream probes (after 2 warmup probes); stream throughput is receiver-side median (Mbps) of 5x4s 1-stream and 3x4s 4-stream transfers (1s warmup); unreliable QUIC datagrams use 1,100-byte payloads (within `max_datagram_size=1414`) over 5s.

## Local host <-> Grok VM

`iroh 1.7.0` established a **direct UDP QUIC hole-punched path** between the local host and the Grok VM in both dial directions, even though the Grok VM advertised only private interface IPs (`172.30.0.2`, `172.17.0.1`) and its `use1-1.relay.n0.iroh.link.` home relay. `iroh`'s `portmapper` mapped the local router automatically, enabling direct punch to the Grok NAT mapping (`3.41.220.x`).

| Path / config | Upgrade from dial | Median RTT | 1-st up / down (Mbps) | 4-st up / down (Mbps) | Datagram loss (25 / 100M) | Client / VM RSS (post-load) | Client / VM CPU |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `iroh` default window, Host -> VM | 1,744 ms (793 ms post-conn) | 237.9 ms | 41.3 / 38.9 | 161.4 / 41.4 | 0.00% / 0.00% | 20.3 / 15.7 MiB | 5.6% / 6.1% |
| `iroh` 16 MiB window, Host -> VM | 1,657 ms (735 ms post-conn) | 238.6 ms | 32.0 / 320.9 | 238.9 / 440.5 | 0.06% / 0.01% | 24.4 / 16.3 MiB | 17.3% / 21.4% |
| `iroh` default window, VM -> Host | 257 ms (0 ms post-conn) | 251.4 ms | 33.7 / 31.7 | 151.7 / 152.3 | - | 15.6 / 17.1 MiB | 6.5% / 4.0% |
| `tailcat 0.8.0` forward, Host -> VM | failed (>15 s, stayed DERP) | 234.3 ms | - / 9.0 (3x4s) | - | - | 51.0 / 31.8 MiB | 7.6% / 6.4% |

- **Flow-control window matters on 238 ms BDP paths:** `iroh`'s default QUIC window is tuned for 100 Mbps at 100 ms RTT (~1.25 MB), capping single-stream throughput near 40 Mbps at 238 ms RTT. Raising `stream_receive_window`, `receive_window`, and `send_window` to 16 MiB lifted VM->Host 1-stream from 38.9 to **320.9 Mbps** (peak 437.9 Mbps) and 4-stream from 41.4 to **440.5 Mbps** (peak 473.3 Mbps), matching direct kernel Tailscale 4-stream rates (441 to 489 Mbps) without root or TUN.
- **Relay-only initial address still upgrades:** dialing the Grok VM with only its `Relay` URL (IPs stripped from the initial `EndpointAddr`) still hole-punched via relay signaling and upgraded to direct UDP (`3.41.220.99`, 238.8 ms RTT, 158.8 / 155.8 Mbps 4-stream).
- **Side-by-side `tailcat 0.8.0`:** in the same environment, `tailcat ping --until-direct` stayed on `DERP(nyc)` for 15 s, `tailcat perf` refused to run over shared DERP, and `tailcat forward` over TCP delivered 9.0 Mbps median (8.74, 13.56, 8.99 Mbps) at 51.0 MiB local RSS / 31.8 MiB VM RSS (vs 20.3 / 15.7 MiB for `iroh`).

## Grok VM <-> Grok VM

Two Grok VMs behind Grok's 5-tuple APDM / non-EIF NAT pool (`3.41.220.x`) **cannot hole-punch directly with `iroh`**:

- **Public `iroh` relay (`use1-1.relay.n0.iroh.link.`):** stayed relayed across 15 s direct wait and 12 min of traffic (`0` direct paths opened). Connect took 19.1 ms; idle RTT median was **35.6 ms** (min 9.4 ms, mean 28.9 ms, max 54.3 ms). Throughput hit a hard **0.38 to 0.39 Mbps (~50 KB/s) per-client cap**: 1-stream upload 0.39 Mbps (5/5 runs: 0.38 to 0.39), 4-stream aggregate upload 0.39 Mbps (0.39 to 0.41), 20s sustained download 0.38 Mbps (0.38 first 10s / 0.39 last 10s), clean fresh-connection 15s download 0.38 Mbps (35.8 ms RTT). Unreliable datagrams dropped 57.5% at 1 Mbps (0.43 Mbps rx) and 98.2% at 25 Mbps (0.44 Mbps rx). Under sustained saturation, relay queueing inflated smoothed RTT to 4.6 s.
- **Control check (Host -> Grok VM, forced relay-only via `clear_ip_transports()` on `use1-1`):** measured the exact same **0.39 Mbps** 1-stream upload and **0.37 Mbps** 10s sustained download (237.3 ms idle RTT), confirming the ~50 KB/s cap is n0's public relay rate limiter, not Grok's gateway or `iroh-relay` itself.
- **Relay disabled (`N0DisableRelay`):** timed out after 12 s with no connection between the two Grok VMs.
- **Unthrottled self-hosted `iroh-relay 1.7.0`:** running a minimal HTTP `iroh-relay 1.7.0` server on a Grok VM with both endpoints forced through it via `clear_ip_transports()` (16 MiB QUIC window, zero direct IP transports) measured the relay software ceiling on Grok VM hardware: **868.9 / 836.0 Mbps** 1-stream median (peak 902.8 Mbps), **881.1 / 874.4 Mbps** 4-stream median, **0.16 ms** loopback relay RTT, **0.00% datagram loss** at 100 and 250 Mbps (`142,038/142,038` packets), and only **4.5 MiB idle / 4.7 MiB active RSS** (5.6 MiB HWM, 1.0 MiB private dirty) for the relay server itself.

## Resilience, footprint, and pure userspace operation

### Path migration and reconnect

Triggered `Endpoint::network_change()` while streaming 200 ms bidirectional heartbeats for 10 s, then closed and reconnected on the same endpoint:

| Scenario | Stream survived `network_change()` | Heartbeats OK / err | Max heartbeat | Reconnect (cold conn) | Reconnect direct upgrade |
| --- | --- | ---: | ---: | ---: | ---: |
| Host <-> Grok VM (direct UDP) | Yes | 24 / 0 | 248.3 ms | 238.3 ms | 238.3 ms (0 ms post-conn) |
| Grok VM <-> Grok VM (`use1-1` relay) | Yes | 49 / 0 | 24.8 ms | 21.7 ms | stayed relayed |

Active QUIC streams survived `network_change()` with zero errors on both direct and relayed paths, and same-endpoint reconnects on the direct path resumed directly in 1 RTT (238.3 ms) without falling back through the relay.

### Memory footprint and userspace guarantees

Measured on the local host against the Grok VM (`VmRSS` / `Private_Dirty` / open FDs / `/dev/net/tun` FDs):

| Process / configuration | VmRSS | Private_Dirty | Open FDs | `/dev/net/tun` FDs |
| --- | ---: | ---: | ---: | ---: |
| `iroh` baseline (before `Endpoint::bind`) | 6.3 MiB | 3.1 MiB | 13 | 0 |
| 1 `iroh::Endpoint`, 0 connections | 18.7 MiB | 6.1 MiB | 18 | 0 |
| 1 `iroh::Endpoint`, 1 / 5 / 10 multiplexed conns | 18.5 / 18.5 / 18.9 MiB | 5.9 / 6.0 / 6.4 MiB | 20 / 20 / 20 | 0 |
| 1 / 5 / 10 separate `iroh::Endpoint` instances | 21.7 / 28.3 / 33.6 MiB | 9.1 / 15.8 / 21.0 MiB | 22 / 50 / 85 | 0 |
| `iroh` server on Grok VM (idle / post-load) | 14.7 / 15.7 MiB | 2.3 / 3.3 MiB | 15 | 0 |
| `iroh-relay 1.7.0` server on Grok VM (idle / active) | 4.5 / 4.7 MiB | 4.5 / 1.0 MiB | - | 0 |
| `tailcat 0.8.0` server on Grok VM (idle / active) | 23.5 / 31.8 MiB | 6.5 / 14.5 MiB | - | 0 |
| `tailcat 0.8.0` client on host (idle / active) | 19.2 / 51.0 MiB | 2.8 / 30.5 MiB | - | 0 |

- **Marginal RAM per tunnel:** multiplexing 10 live peer connections on one `iroh::Endpoint` added **444 KiB total (~0.05 MiB/tunnel)** and **0 extra file descriptors**. Even creating 10 separate `Endpoint` instances added **1.32 MiB per endpoint**, compared to ~11 MiB/tunnel for `wireguard-go` / `tailcat`.
- **Zero privileges / zero TUN:** every Grok VM test ran as `uid=1000` with `CapEff=0000000000000000` and `0` `/dev/net/tun` file descriptors.

## Cross-transport summary

| Transport | Scope | Path | Median RTT | 1-stream / 4-stream | Sustained / notes | Pure userspace (no TUN/root) |
| --- | --- | --- | ---: | ---: | --- | --- |
| `iroh 1.7.0` (16 MiB win) | Host <-> Grok | Direct UDP QUIC | 238.6 ms | 320.9 / 440.5 Mbps (VM->Host) | 238.9 Mbps 4-st Host->VM; 1.66 s punch | Yes (~0.05 MiB/mux conn) |
| Kernel Tailscale | Host <-> Grok | Direct UDP WG | 249 to 254 ms | 96 to 110 / 441 to 489 Mbps (VM->Host) | 128 to 184 Mbps 4-st Host->VM; needs router UPnP | No (kernel TUN) |
| `tailcat 0.8.0` | Host <-> Grok | Relayed `DERP(nyc)` | 234.3 ms | 9.0 Mbps (1-st TCP fwd) | Failed direct upgrade in 15 s; 51 MiB host RSS | Yes (~11 MiB/tunnel) |
| `iroh 1.7.0` (public `use1-1`) | Grok <-> Grok | Relayed HTTP/WS | 35.6 ms | 0.39 / 0.39 Mbps | 0.38 Mbps sustained; n0 public ~50 KB/s cap | Yes |
| `iroh-relay 1.7.0` (self-hosted) | Grok local ceiling | Relayed HTTP/WS | 0.16 ms (local) | 868.9 / 881.1 Mbps | 0% dgram loss @ 250M; 4.7 MiB relay RSS | Yes |
| `tailcat 0.8.0` (public DERP) | Grok <-> Grok | Relayed DERP | 9.4 to 16.8 ms | 22.2 Mbps | ~22 Mbps public DERP cap | Yes |
| ZeroTier `libzt` (isolated) | Grok <-> Grok | Relayed root | 317.2 ms | 4.2 Mbps | Userspace socket SDK | Yes |
| CF Realtime TURN + kernel WG | Grok <-> Grok | Relayed TURN (UDP 3478) | 6.3 to 6.6 ms | 146 to 157 / 137 to 146 Mbps | 155.5 Mbps 60s; exceeds CF 50 to 100 Mbps FAQ note | No (kernel `wg0` + shim) |
| EC2 `c8gn.medium` WG hub (MTU 1420) | Grok <-> Grok | Regional UDP 40000 | 4.1 to 4.3 ms | 998 to 1,054 / 1,079 to 1,341 Mbps | 1,000.0 Mbps flat 240s; $0.065/hr + $0.02/GB | No (kernel `wg0`) |
| EC2 `c8gn.medium` Peer Relay (MTU 1420) | Grok <-> Grok | Regional UDP 40000 | 5.1 to 5.4 ms | 939 to 1,462 / 1,028 to 1,194 Mbps | 963.5 Mbps 240s; E2E encrypted; needs Headscale | No (kernel TUN) |

**Takeaway:** `iroh` is a strong fit for **Host <-> Grok VM** direct userspace transport (reliable 1.7 s direct UDP hole punch, up to 440 Mbps with tuned QUIC windows, seamless `network_change()` survival, and ~0.05 MiB per multiplexed tunnel with zero TUN or root). For **Grok VM <-> Grok VM**, Grok's symmetric APDM NAT still forces relaying, and n0's public relays throttle bulk data to ~0.39 Mbps (55x slower than public Tailscale DERP). Using `iroh` for high-throughput Grok VM <-> Grok VM traffic requires hosting a regional `iroh-relay` (whose software easily handles ~870 Mbps in ~5 MiB RAM).
