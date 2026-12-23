# Secure managed Nomad

Sortie can run its managed Nomad server with mutual TLS for HTTP and RPC and with optional ACLs. The server API stays on `127.0.0.1:4646`. Only server RPC on port 4647 needs to be reachable from workers. Set `SORTIE_NOMAD_IP` to the controller's private IPv4 address or use its detected Tailscale address. Limit remote RPC access to the worker network.

## Controller

Create a dedicated Nomad CA and separate certificates for the server, CLI and each worker. Nomad 2.1.1 provides `nomad tls ca create` and `nomad tls cert create -server|-cli|-client`. Use the default `global` region and `nomad` domain. The server certificate requires the `server.global.nomad` DNS SAN and the `127.0.0.1` IP SAN, which Nomad's defaults include. Put the following files in a private directory and set the private keys to mode 0600.

| Filename | Certificate or key |
| --- | --- |
| `ca.pem` | Nomad CA certificate |
| `server.pem` and `server-key.pem` | Server certificate and private key |
| `cli.pem` and `cli-key.pem` | CLI client certificate and private key |

Set `SORTIE_NOMAD_TLS_DIR` to that directory before `sortie nomad start`. For ACLs, create a file with mode 0600 containing a cryptographically random lowercase UUID and set `SORTIE_NOMAD_TOKEN_FILE` to its path. On a new ACL database, Sortie bootstraps this UUID as the initial management token. On an already bootstrapped database, provide an existing management token for that cluster. Protect this file and keep a copy for recovery. Use separate policy-scoped tokens for other Nomad users and for workloads.

Sortie records the configured paths under its Nomad state directory. Subsequent starts, status checks, stops and drains reuse these settings. Enable TLS or add ACLs while the managed server is stopped. A start with new settings fails while the server runs. To replace certificates or tokens at the saved paths, stop and restart the cluster, keeping the old credentials valid until the server has stopped.

When invoking HashiCorp's `nomad` CLI directly, set `NOMAD_ADDR=https://127.0.0.1:4646`, `NOMAD_CACERT` to the CA file, `NOMAD_CLIENT_CERT` and `NOMAD_CLIENT_KEY` to the CLI pair, and, for ACLs, load `NOMAD_TOKEN` from the token file into the command environment.

## Workers

In a mode-0600 Sortie worker env file, encode each value below as one standard base64 line. On Linux, `base64 -w 0 FILE` produces the required format.

| Env key | Value |
| --- | --- |
| `NOMAD_CA_B64` | Controller's CA certificate |
| `NOMAD_CERT_B64` | This worker's Nomad client certificate |
| `NOMAD_KEY_B64` | This worker's private key |
| `NOMAD_ACL` | Set to `1` when the server uses ACLs |

Keep the CA signing key, server key, CLI key and management token on the controller. A managed worker needs no ACL token. Sortie uploads its credentials over SSH, and the profile writes them into private files in the session directory. With TLS enabled, the profile accepts private IPv4 RPC endpoints, including tailnet addresses, and verifies the Nomad server role and region. Its HTTPS API requires a client certificate and stays on loopback. TLS mode configures the agent through the profile and accepts no extra agent arguments.

```sh
sortie run -d --keep --env-file worker.env nomad
sortie drain WORKER_ID
# After migration completes:
sortie rm WORKER_ID
```

Nomad registers the worker automatically. Sortie waits for the managed server to report a ready node with the session ID in its metadata. `sortie drain` requests migration before removal. On an orderly shutdown, the worker agent leaves the cluster. Nomad updates its record to `down` after heartbeat expiry and retains its history. An abrupt loss also relies on heartbeat expiry.

External TLS servers use the same worker certificate variables, with explicit private RPC endpoints in `NOMAD_SERVERS`. For an external ACL cluster that permits certificate-based client registration, add a worker-only `NOMAD_WORKER_TOKEN` with agent and node read permissions so Sortie can verify the worker via its local API.
