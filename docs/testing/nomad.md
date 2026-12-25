# Managed Nomad integration test

Run one at a time as a regular user on Linux amd64/arm64 (Go, Python 3.10+, free TCP 4646–4648 and UDP 4648). Supply the matching [Nomad 2.1.1 ZIP](https://releases.hashicorp.com/nomad/2.1.1/) — verified against Sortie's pinned SHA-256 and installed into a fresh `XDG_STATE_HOME` (offline, no credentials):

```sh
go build -o /tmp/sortie-nomad-e2e ./cmd/sortie
python3 scripts/e2e-nomad/run.py /tmp/sortie-nomad-e2e /path/to/nomad_2.1.1_linux_amd64.zip
```

Places two concurrent `raw_exec` marker allocations on two loopback clients (as the calling user), holds past idle threshold, restarts via `sortie nomad start` (verifying allocation IDs and processes survive), schedules another allocation, completes and purges both jobs, stops clients, waits for idle supervisor shutdown, and restarts to confirm purge persisted. Cleans up processes/temp state on exit; prints logs on failure. Covers managed control plane and scheduling without Sortie worker provisioning.

## SSH worker with mTLS and ACLs

Linux amd64; same binary, archive, and free ports plus Bash, tmux, OpenSSL 3, curl, and standard Linux tools. Run separately from the two-client test using absolute paths:

```sh
SORTIE_NOMAD_E2E_BINARY=/tmp/sortie-nomad-e2e \
SORTIE_NOMAD_E2E_ZIP=/path/to/nomad_2.1.1_linux_amd64.zip \
go test -count=1 -timeout=4m -v ./scripts/e2e-nomad
```

Starts an ephemeral key-authenticated loopback SSH server (pinned host key), pre-stages checksum-verified Nomad in the guest cache, and runs the stock Nomad profile over SSH in a private tmux socket via a fixture `sudo` shim (runs agent as calling user with temp guest data dir, loopback, and `raw_exec`).

Verifies mTLS client-cert enforcement, ACL rejection without token, node-read token scoping (can list nodes, cannot list jobs), registered worker's Sortie session ID and credential modes, running and purging a batch task, worker removal via Sortie, and managed server stop — all in temporary dirs.
