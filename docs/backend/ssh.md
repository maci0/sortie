# Existing SSH server

![Sortie verifies the host key, connects to the existing SSH server, and runs the profile as the login user.](../assets/diagrams/backend-ssh.svg)

```sh
sortie doctor --backend=ssh --host=user@buildbox:22 --profile=shell
sortie run --backend=ssh --host=user@buildbox:22 --name build -d shell
sortie exec build -- uname -a
sortie ssh build
```

Prereqs: launcher pubkey authorized, verified server key in `~/.ssh/known_hosts`; server needs `bash`, `git`, `tmux`, `curl`, `sha256sum`/`shasum` (Zig: +`jq`, `xz`).

Direct TCP SSH via file key/agent (defaults: port 22, local user). SSH probe reports status. Profiles run as login user. `rm` cleans session dir; host stays up.

## Reuse a host

Real hostname/IP + port (bracketed IPv6); OpenSSH aliases/jump hosts ignored. Defaults: `SORTIE_HOST` or [context](../setup/README.md). No rendezvous/cloud login.

`sortie cp` ([transfers](../fleet/README.md#transfers-and-cleanup)); `sortie port build 8080:80` (loopback tunnel if forwarding allowed). Post-`rm`, outside files and host changes persist. Check port/host-lock needs before replicas.
