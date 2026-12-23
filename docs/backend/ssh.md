# Existing SSH server

![Sortie verifies the host key, connects to the existing SSH server and runs the profile as the login user.](../assets/diagrams/backend-ssh.svg)

```sh
sortie doctor --backend=ssh --host=user@buildbox:22 --profile=shell
sortie run --backend=ssh --host=user@buildbox:22 --name build -d shell
sortie exec build -- uname -a
sortie ssh build
```

Authorize the launcher's public key and record the verified server key in `~/.ssh/known_hosts`. Provide bash, git, tmux, curl and either sha256sum or shasum on the server. Zig projects also need jq and xz.

Sortie connects directly over TCP with the configured file key or ssh-agent, defaulting to port 22 and the local username. An SSH probe reports machine status. Profiles run as the login user. Session removal cleans up the work and leaves the server running.

## Reuse a host

Use the real host name or IP and port, with an IPv6 address in brackets; a local OpenSSH alias or jump-host configuration does not supply the endpoint. Set a reusable host with `SORTIE_HOST` or a [context](../setup/README.md). Direct SSH needs no rendezvous or cloud login.

Use `sortie cp` for [file transfers](../fleet/README.md#transfers-and-cleanup) and `sortie port build 8080:80` for a temporary loopback tunnel if the SSH server permits forwarding. After closing the shell, `sortie rm build` removes the session; files outside its directory and host changes made by workloads can persist. Check port and host-lock requirements before starting replicas on one server.
