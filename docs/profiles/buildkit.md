# BuildKit

One `buildctl build` in disposable `moby/buildkit:buildx-stable-1` (auto-pulled). Req: worker Docker Engine + socket access or passwordless sudo. `--workdir` → `/workspace`; trailing args → `buildctl build` (example context/Dockerfile: `/srv/project/src`).

```sh
sortie run --backend=ssh --host=builder -d --workdir=/srv/project buildkit \
  --frontend dockerfile.v0 --local context=src --local dockerfile=src \
  --output type=oci,dest=/workspace/image.tar
sortie wait ID
sortie cp ID:/srv/project/image.tar ./image.tar
sortie rm ID
```

Cloud: `--keep` for post-exit retrieval. Returns build exit status. Exit/`stop`/`rm` deletes container + cache; workspace files persist (may be root-owned). Internal Unix socket, no ports; privileged + workspace write (trusted inputs only). Direct on worker; no profile env.
