# Secure managed Nomad

Sortie's managed Nomad server supports mTLS (HTTP/RPC) and optional ACLs. HTTP stays on `127.0.0.1:4646`; only RPC (TCP 4647) needs worker reachability. Set `SORTIE_NOMAD_IP` to the controller's private IPv4 or use its detected Tailscale address, and restrict RPC to the worker network.

## Controller

Create a dedicated Nomad CA plus server, CLI, and per-worker certs (`nomad tls ca create` and `nomad tls cert create -server|-cli|-client` in Nomad 2.1.1; default `global` region, `nomad` domain; server cert requires `server.global.nomad` DNS SAN and `127.0.0.1` IP SAN, included by default). Place in a private dir with mode 0600 private keys:

| Filename | Certificate or key |
| --- | --- |
| `ca.pem` | Nomad CA certificate |
| `server.pem` and `server-key.pem` | Server certificate and private key |
| `cli.pem` and `cli-key.pem` | CLI client certificate and private key |

Set `SORTIE_NOMAD_TLS_DIR` before `sortie nomad start`. For ACLs, set `SORTIE_NOMAD_TOKEN_FILE` to a mode-0600 file containing a cryptographically random lowercase UUID (bootstrapped as initial management token on new databases, or an existing management token otherwise; back it up and issue separate policy-scoped tokens for users/workloads).

Paths persist in Nomad's state dir and are reused on subsequent starts, status, stops, and drains. Enable TLS/ACLs only while stopped (starting with new settings fails while running). To rotate certs/tokens in place, keep old credentials valid until the server stops, then restart.

For direct `nomad` CLI access: set `NOMAD_ADDR=https://127.0.0.1:4646`, `NOMAD_CACERT`, `NOMAD_CLIENT_CERT`, `NOMAD_CLIENT_KEY`, and (with ACLs) `NOMAD_TOKEN` from the token file.

## Workers

In a mode-0600 Sortie worker env file, encode each value below as one standard base64 line. On Linux, `base64 -w 0 FILE` produces the required format.

| Env key | Value |
| --- | --- |
| `NOMAD_CA_B64` | Controller's CA certificate |
| `NOMAD_CERT_B64` | This worker's Nomad client certificate |
| `NOMAD_KEY_B64` | This worker's private key |
| `NOMAD_ACL` | Set to `1` when the server uses ACLs |

Keep CA, server, and CLI keys plus the management token on the controller; managed workers need no ACL token. Sortie uploads credentials over SSH into private files in the session dir. Under TLS, the profile accepts private IPv4 RPC endpoints (including tailnet), verifies server role/region, binds loopback HTTPS requiring client certs, and rejects extra agent args.

```sh
sortie run -d --keep --env-file worker.env nomad
sortie drain WORKER_ID
# After migration completes:
sortie rm WORKER_ID
```

Workers register automatically; Sortie waits for a ready node carrying the session ID in metadata. `sortie drain` migrates work before removal. On orderly shutdown, workers leave the cluster; Nomad marks them `down` after heartbeat expiry (same on abrupt loss) while keeping history.

External TLS servers use the same worker cert variables plus explicit private `NOMAD_SERVERS` RPC endpoints; for external ACL clusters permitting cert-based registration, add a worker-only `NOMAD_WORKER_TOKEN` (agent/node read) for local API readiness checks.
