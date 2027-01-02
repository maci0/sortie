# macOS (Tart provider and SSH)

Run Sortie against licensed Apple Silicon macOS VMs (via [Tart](https://tart.run) + Virtualization.framework/HVF) or a persistent Apple Silicon / AWS EC2 Mac host over [SSH](ssh.md).

## Tart provider

`scripts/sortie-provider-tart.sh` is an [external provider](provider.md) that clones, boots, and deletes one Tart VM per session on an Apple Silicon Mac (locally on macOS, or on a remote Mac over SSH from Linux/macOS).

### Set up

Needs bash 5 (stock macOS has 3.2), `jq`, and `ssh-keyscan` on the launcher (plus `tart` on the Mac host). Install on `PATH`:

```sh
install -m 755 scripts/sortie-provider-tart.sh ~/.local/bin/sortie-provider-tart
```

Bake your SSH public key into a local Tart base image once (stock Cirrus images default to `admin`/`admin` password auth):

```sh
tart clone ghcr.io/cirruslabs/macos-sequoia-base:latest macos-sortie-base
# Boot once, authorize your ~/.ssh/id_ed25519.pub in ~admin/.ssh/authorized_keys, then stop it.
```

Launch a local Tart VM on Apple Silicon macOS:

```sh
sortie doctor --backend=provider --provider=tart --profile=shell
sortie run --backend=provider --provider=tart --provider-opt=image=macos-sortie-base -d --name mac1 shell
sortie ssh mac1 -- uname -a
sortie rm mac1
```

From a Linux launcher targeting a remote Apple Silicon Mac (`mac-mini` in `~/.ssh/config`, key-auth SSH with `tart` on its `PATH` and the Mac's subnet reachable over LAN/Tailscale):

```sh
sortie run --backend=provider --provider=tart \
  --provider-opt=host=mac-mini \
  --provider-opt=image=macos-sortie-base \
  --provider-opt=cpu=4 --provider-opt=memory=8192 \
  -d --name mac1 shell
```

### Options

| `--provider-opt` | Default | Meaning |
| --- | --- | --- |
| `image` | `ghcr.io/cirruslabs/macos-sequoia-base:latest` | Base Tart image or OCI ref to clone |
| `user` | `admin` | SSH login user on the macOS guest |
| `host` | `$SORTIE_TART_HOST` (empty = local) | `~/.ssh/config` alias of remote Apple Silicon Mac hosting `tart` (no `@` or `/`) |
| `cpu` | image default | vCPU count (`1`–`64`) |
| `memory` | image default | RAM in MiB (`1024`–`262144`) |
| `disk` | image default | Disk size in GB (`20`–`2000`) |
| `ip-wait` | `90` | Seconds to wait for `tart ip --wait` (`5`–`600`) |

### Lifecycle and security

- **Handle:** `sortie-SESSION_ID` (local) or `HOST:sortie-SESSION_ID` (remote Mac). Emitted before `tart clone` so interrupted launches stay releasable via `sortie rm`.
- **Host key:** `provision` scans the VM's `ssh-ed25519` key via `ssh-keyscan` and returns `host_key`, so Sortie pins it without touching `~/.ssh/known_hosts`.
- **Cleanup:** `sortie rm` runs `tart stop` + `tart delete` (idempotent).

## Direct SSH (Apple Silicon Mac or AWS EC2 Mac)

For a persistent Mac host (local LAN/Tailscale Mac Studio/Mini or an AWS EC2 Mac Dedicated Host), use `--backend=ssh` directly (no provider needed; `sortie rm` leaves the Mac running):

```sh
sortie doctor --backend=ssh --host=admin@mac-mini --profile=shell
sortie run --backend=ssh --host=admin@mac-mini -d --name mac-host shell
sortie exec mac-host -- sw_vers
sortie rm mac-host
```
