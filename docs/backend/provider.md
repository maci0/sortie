# External provider

![Sortie runs the provider provision action, reads handle and address from stdout, and connects over SSH.](../assets/diagrams/backend-provider.svg)

With `sortie-provider-lab` on PATH:

```sh
sortie doctor --backend=provider --provider=lab --profile=shell
sortie run --backend=provider --provider=lab --name labbox -d shell
sortie inspect labbox
sortie ssh labbox
```

`provision` takes session ID, SSH pubkey, `--provider-opt=KEY=VALUE`; returns handle (<=256B, no spaces, `/`, `@`, `;`, leading `-`; invalid refused, unreleasable), TCP SSH addr, optional host key (else `known_hosts`).

`status ID` -> `status HANDLE`; `rm` -> `release HANDLE`. Must be idempotent on `provision` per session and accept `release` post-delete. `release` timeout: 10m (2m failed-launch cleanup), keeping session for retry. Default: `SORTIE_PROVIDER` or [context](../setup/README.md). [Protocol/limits](../project/architecture.md#external-providers).

## Cloud-init

Post-connect waits for running cloud-init (counts toward startup limit) to avoid package collisions; fatal errors warn + continue; no delay if absent. User data MUST NOT reboot (ends launch).

Example authorizing Sortie's key and setting a returnable host key (needs `jq`, `ssh-keygen`; replace marked lines with your vendor API):

```bash
#!/usr/bin/env bash
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cat >"$tmp/request"
ssh-keygen -q -t ed25519 -N '' -C '' -f "$tmp/host"
{
  echo '#cloud-config'
  jq --rawfile private "$tmp/host" --rawfile public "$tmp/host.pub" '{
    ssh_authorized_keys: [.pubkey],
    ssh_keys: {ed25519_private: $private, ed25519_public: ($public | rtrimstr("\n"))},
    packages: ["git", "tmux"]
  }' "$tmp/request"
} >"$tmp/user-data"
# Create the machine from "$tmp/user-data", or return the one already created for this session_id.
handle=vm-1 addr=203.0.113.7:22
jq -cn --arg handle "$handle" --arg addr "$addr" --rawfile public "$tmp/host.pub" \
  '{handle: $handle, addr: $addr, user: "ubuntu", host_key: ($public | rtrimstr("\n") | rtrimstr(" "))}'
```

`user` = image default login. User data holds private host key (keep out of logs) and is often readable by all VM procs (no other secrets). Pass custom user data by path (`--provider-opt=user-data=./cloud.yaml`), not contents. Non-boot setup: `sortie run --setup=FILE`.

Sortie ships two providers: [EC2](ec2.md) and [Tart (macOS)](tart.md).

## Before release

Trusted provider only; keep installed while sessions exist. `--provider-opt=KEY=VALUE` pre-profile (e.g. `region=west`) is in argv; keep creds in provider config. No cloud rendezvous.

`sortie cp` pre-`sortie rm labbox`. Unlike [SSH](ssh.md), `rm` releases machine (`rm --dry-run labbox` previews).
