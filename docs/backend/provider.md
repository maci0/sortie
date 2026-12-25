# External provider

![Sortie calls the provider’s provision action, reads the handle and address from stdout and connects over SSH.](../assets/diagrams/backend-provider.svg)

With `sortie-provider-lab` on the launcher's PATH, run:

```sh
sortie doctor --backend=provider --provider=lab --profile=shell
sortie run --backend=provider --provider=lab --name labbox -d shell
sortie inspect labbox
sortie ssh labbox
```

Sortie runs `provision` with a session ID, SSH public key, and any `--provider-opt=KEY=VALUE` pairs; the provider returns a machine handle (≤256 bytes, no spaces, `/`, `@`, `;`, or leading `-`; others are refused and cannot be released) and TCP SSH address. Sortie records the handle, verifies the returned host key (or uses `known_hosts`), and runs the profile over SSH.

`sortie status ID` calls `status HANDLE`; removal calls `release HANDLE`. Providers must be idempotent on `provision` for the same session and accept `release` after deletion. Sortie aborts `release` after 10 minutes (2 minutes during failed-launch cleanup) and keeps the session so `sortie rm` can be retried. Set a reusable provider via `SORTIE_PROVIDER` or a [context](../setup/README.md). [Protocol, request fields and response limits](../project/architecture.md#external-providers)

## Cloud-init

After connecting, Sortie waits for any running cloud-init to finish (counting toward the startup limit) so package installs do not collide with uploads, setup scripts, or the profile; fatal cloud-init errors warn and continue, and machines without cloud-init are not delayed. Do not let user data reboot the machine (ends the launch).

A provider can use cloud-init to authorize Sortie's public key and set a returnable host key (`jq` and `ssh-keygen`; replace the marked lines with your vendor API):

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

`user` is the image's default login. User data contains the machine's private host key (keep it out of logs), and many vendors expose user data to all processes on the machine (put no other secrets in it). To accept custom user data, pass a path like `--provider-opt=user-data=./cloud.yaml`, not its contents. For non-boot steps on any backend, use `sortie run --setup=FILE`.

## Before release

Use only a trusted provider executable and keep it installed while its sessions exist. Pass `--provider-opt=KEY=VALUE` before the profile (e.g. `--provider-opt=region=west`); options appear on argv, so keep credentials in the provider's own config. No cloud rendezvous is used.

Collect files with `sortie cp` before `sortie rm labbox`. Unlike plain [SSH](ssh.md), removal asks the provider to release the machine; preview with `sortie rm --dry-run labbox`.
