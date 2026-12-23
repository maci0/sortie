# External provider

![Sortie calls the provider’s provision action, reads the handle and address from stdout and connects over SSH.](../assets/diagrams/backend-provider.svg)

With `sortie-provider-lab` on the launcher's PATH, run:

```sh
sortie doctor --backend=provider --provider=lab --profile=shell
sortie run --backend=provider --provider=lab --name labbox -d shell
sortie inspect labbox
sortie ssh labbox
```

Sortie invokes the executable's `provision` command with a session ID, SSH public key and any repeated `--provider-opt=KEY=VALUE` settings. The provider returns a machine handle and TCP SSH address. A handle has at most 256 bytes, no space, `/`, `@` or `;`, and no leading `-`: Sortie refuses any other and cannot release its machine. Sortie records the handle, verifies the returned host key or uses known_hosts, then runs the profile over SSH.

`sortie status ID` calls the provider's `status HANDLE`. Removal calls `release HANDLE` to delete the machine. Providers must reuse the machine when provisioning the same session again and accept release after deletion. Sortie stops a release after 10 minutes, or 2 minutes into the cleanup of a failed launch, and keeps the session, so run `sortie rm` again. Set a reusable provider name with `SORTIE_PROVIDER` or a [context](../setup/README.md). [Protocol, request fields and response limits](../project/architecture.md#external-providers)

## Cloud-init

After connecting, Sortie waits for a running cloud-init to finish, so its package installs do not collide with uploads, setup scripts or the profile. The wait counts toward the startup limit. If cloud-init reports a fatal error, Sortie warns and continues. Machines without cloud-init are not delayed. Do not let user data reboot the machine: that ends the launch.

A provider can use cloud-init to authorize Sortie's public key and set a host key it can return. This `provision` step needs `jq` and `ssh-keygen`; replace the marked lines with your vendor's API:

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

`user` is the image's default login. The user data holds the machine's private host key, so keep it out of logs. Many vendors also expose user data to every process on the machine: put no other secrets in it. To accept your own user data, take a path such as `--provider-opt=user-data=./cloud.yaml`, not its contents. For steps that do not need to run at boot, use `sortie run --setup=FILE` with any backend.

## Before release

Use only a trusted provider executable. Keep it installed while its sessions exist. Pass provider-specific settings before the profile, for example `--provider-opt=region=west` if supported. Options appear on the command line, so keep credentials in the provider’s own configuration. No cloud rendezvous is used.

Collect files with `sortie cp` before `sortie rm labbox`. Unlike a plain [SSH session](ssh.md), removal asks the provider to release the machine. Preview targets with `sortie rm --dry-run labbox`.
