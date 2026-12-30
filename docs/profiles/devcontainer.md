# Dev Container

Req: `devcontainer` (`PATH`), Docker Engine, direct SSH user Docker socket access, `--workdir` with `.devcontainer/devcontainer.json` or `.devcontainer.json`.

```sh
sortie run --backend=ssh --host=devbox -d --workdir=/srv/project devcontainer
sortie wait ID
sortie ssh ID 'env -u DOCKER_CONTEXT DOCKER_HOST=unix:///var/run/docker.sock devcontainer exec --workspace-folder /srv/project bash'
```

Cloud: `--keep`. `sortie logs ID` = CLI output; exits with `devcontainer up` status. Persistent worker: remove containers via Docker/Compose, then `sortie rm ID`. Local Docker socket, no added ports. Trusted workspaces only (lifecycle cmds, host mounts; publish only private/loopback ports). Direct on worker; no args/profile env.
