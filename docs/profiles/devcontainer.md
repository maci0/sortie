# Dev Container

The `devcontainer` profile starts a Dev Container in an existing worker workspace. Install the Dev Container CLI (`devcontainer` on PATH) and Docker Engine first. The SSH user must have direct access to the local Docker socket. Set `--workdir` to a directory containing `.devcontainer/devcontainer.json` or `.devcontainer.json`.

```sh
sortie run --backend=ssh --host=devbox -d --workdir=/srv/project devcontainer
sortie wait ID
sortie ssh ID 'env -u DOCKER_CONTEXT DOCKER_HOST=unix:///var/run/docker.sock devcontainer exec --workspace-folder /srv/project bash'
```

Use the returned session ID in the remaining commands. Use `--keep` on cloud runs to retain the machine after startup. `sortie logs ID` shows the CLI output. The profile exits when `devcontainer up` finishes and returns its status. On a persistent worker, remove the workspace containers with Docker or Docker Compose when finished, then remove the Sortie session with `sortie rm ID`.

The profile uses the local Docker socket and adds no port bindings. Use a trusted workspace whose settings and Compose files publish only private or loopback ports. Dev Container configurations can run lifecycle commands and request host mounts. Run this profile directly on the worker. It takes no arguments and requires no profile environment variables.
