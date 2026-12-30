# Docker

Starts Docker Engine, waits for local Unix socket. Installs `docker.io` via apt if missing (other distros: preinstall Docker+service). Req: root/passwordless sudo.

```sh
sortie run -d --keep docker
sortie wait ID
sortie ssh ID 'sudo -n docker run --rm hello-world'
sortie rm ID
```

Cloud: `--keep`; omit `sudo -n` if root/Docker-enabled. Direct on worker; no args/profile env. Uses system service if present (service config controls endpoints), else `dockerd` on Unix socket (`/var/log/sortie-dockerd.log`). Persistent SSH: `rm` keeps Docker+data. Feeds [BuildKit](buildkit.md)/[Dev Containers](devcontainer.md).
