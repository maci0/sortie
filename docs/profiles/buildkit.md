# BuildKit

The `buildkit` profile runs one `buildctl build` in a disposable BuildKit container. Start Docker Engine on the worker first. The SSH user needs access to the local Docker socket or passwordless sudo. Docker pulls `moby/buildkit:buildx-stable-1` if the image is absent.

Set `--workdir` to a worker directory, which BuildKit sees at `/workspace`. Arguments after `buildkit` are flags for `buildctl build`. This example uses the context and Dockerfile in `/srv/project/src`.

```sh
sortie run --backend=ssh --host=builder -d --workdir=/srv/project buildkit \
  --frontend dockerfile.v0 --local context=src --local dockerfile=src \
  --output type=oci,dest=/workspace/image.tar
sortie wait ID
sortie cp ID:/srv/project/image.tar ./image.tar
sortie rm ID
```

Replace `ID` with the returned session ID. For post-exit retrieval on cloud VMs, add `--keep`. The profile returns the build exit status. Finishing, `sortie stop` or `sortie rm` removes the container and its internal cache; workspace files persist on the worker and may belong to root.

BuildKit uses an internal Unix socket and publishes no ports. The container runs privileged with write access to the workspace, so build only trusted inputs. Run this profile directly on the worker; it requires no profile environment variables.
