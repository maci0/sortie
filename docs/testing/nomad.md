# Managed Nomad integration test

Run singly as regular user on Linux amd64/arm64 (Go, Python 3.10+, free TCP 4646–4648, UDP 4648) w/ matching [Nomad 2.1.1 ZIP](https://releases.hashicorp.com/nomad/2.1.1/) (Sortie-pinned SHA-256 verified, installed into fresh `XDG_STATE_HOME`; offline, no creds):

```sh
go build -o /tmp/sortie-nomad-e2e ./cmd/sortie
python3 scripts/e2e-nomad/run.py /tmp/sortie-nomad-e2e /path/to/nomad_2.1.1_linux_amd64.zip
```

Places 2 concurrent `raw_exec` marker allocs on 2 loopback clients (calling user), holds past idle threshold, restarts via `sortie nomad start` (alloc IDs + procs survive), schedules 3rd alloc, completes + purges both jobs, stops clients, waits for idle supervisor shutdown, restarts to confirm purge persisted. Cleans procs/temp state on exit; logs on fail. Covers managed control plane + scheduling (no Sortie worker provisioning).

## SSH worker with mTLS and ACLs

Linux amd64; same binary, ZIP, free ports + Bash, tmux, OpenSSL 3, curl, standard Linux tools. Run separately from 2-client test w/ abs paths:

```sh
SORTIE_NOMAD_E2E_BINARY=/tmp/sortie-nomad-e2e \
SORTIE_NOMAD_E2E_ZIP=/path/to/nomad_2.1.1_linux_amd64.zip \
go test -count=1 -timeout=4m -v ./scripts/e2e-nomad
```

Starts ephemeral key-auth loopback SSH server (pinned host key), pre-stages SHA-256-verified Nomad in guest cache, runs stock Nomad profile over SSH in private tmux socket via fixture `sudo` shim (calling user, temp guest data dir, loopback, `raw_exec`).

Verifies: mTLS client-cert enforcement, ACL rejection sans token, node-read token scoping (lists nodes, cannot list jobs), registered worker's Sortie session ID + cred modes, batch task run/purge, Sortie worker `rm`, managed server stop (temp dirs).
