# Secure managed Nomad

Supports mTLS (HTTP/RPC) + optional ACLs. HTTP binds `127.0.0.1:4646`; only RPC (TCP 4647) needs worker reachability. Set `SORTIE_NOMAD_IP` (private IPv4) or use detected Tailscale IP; restrict RPC to worker network.

## Controller

Create dedicated Nomad CA + server/CLI/per-worker certs (`nomad tls ca create`, `nomad tls cert create -server|-cli|-client` in Nomad 2.1.1; defaults: `global` region, `nomad` domain; server cert needs `server.global.nomad` DNS SAN + `127.0.0.1` IP SAN, default-included). Private dir, mode `0600` private keys:

| File | Contents |
| --- | --- |
| `ca.pem` | Nomad CA cert |
| `server.pem`, `server-key.pem` | Server cert + key |
| `cli.pem`, `cli-key.pem` | CLI client cert + key |

Set `SORTIE_NOMAD_TLS_DIR` before `sortie nomad start`. ACLs: `SORTIE_NOMAD_TOKEN_FILE` = mode-`0600` file with crypto-random lowercase UUID (bootstrapped as initial mgmt token on new DB, or existing mgmt token; back up; issue policy-scoped tokens for users/workloads).

Paths persist in Nomad state dir (reused on start/status/stop/drain). Enable TLS/ACLs only while stopped (changing while running fails). In-place rotation: keep old creds valid until stop, then restart.

Direct `nomad` CLI: `NOMAD_ADDR=https://127.0.0.1:4646`, `NOMAD_CACERT`, `NOMAD_CLIENT_CERT`, `NOMAD_CLIENT_KEY`, and `NOMAD_TOKEN` (with ACLs).

## Workers

Mode-`0600` worker env file, single-line standard base64 (`base64 -w 0 FILE` on Linux):

| Env key | Value |
| --- | --- |
| `NOMAD_CA_B64` | Controller CA cert |
| `NOMAD_CERT_B64` | Worker client cert |
| `NOMAD_KEY_B64` | Worker private key |
| `NOMAD_ACL` | `1` if server uses ACLs |

Keep CA/server/CLI keys + mgmt token on controller; managed workers need no ACL token. Uploaded via SSH to private session-dir files. Under TLS: profile accepts private IPv4 RPC (incl. tailnet), verifies server role/region, binds loopback HTTPS requiring client certs, rejects extra agent args.

```sh
sortie run -d --keep --env-file worker.env nomad
sortie drain WORKER_ID
# After migration completes:
sortie rm WORKER_ID
```

Workers auto-register; Sortie waits for ready node with session ID metadata. `sortie drain` migrates work pre-removal. Orderly shutdown leaves cluster; Nomad marks `down` after heartbeat expiry (same on abrupt loss), keeps history.

External TLS servers: same cert vars + explicit private `NOMAD_SERVERS` RPC endpoints; external ACL clusters permitting cert registration: add worker-only `NOMAD_WORKER_TOKEN` (agent/node read) for local API readiness.
