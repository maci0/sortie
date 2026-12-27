# Distributed Blender rendering with Sortie

Assign workers disjoint frame ranges so each frame renders once with the scene’s render engine. Sortie starts Blender in background mode with embedded Python auto-execution disabled.

For a first run, follow the [eight-frame example](#end-to-end-example-render-eight-frames). It uses two SSH workers and requires no shared filesystem.

## Where the frames go

![Sortie launches render-a and render-b over SSH. Both read shared scene assets, render disjoint PNG ranges, and write to the shared mount read by the launcher.](../assets/diagrams/profiles-blender.svg)

Blender writes the main render as numbered PNGs. Sortie carries only commands and logs over SSH, so choose shared storage or copy inputs and outputs with `sortie cp`, managed transfers or rsync.

| Output location | How to collect the sequence |
| --- | --- |
| Directory exported by the launcher | Both workers write directly to the launcher's disk. |
| Share mounted on the launcher and workers | Read completed frames from the launcher's mount. |
| Share mounted only on workers | After both sessions finish, copy the complete sequence from either worker. |
| Worker-local disks | Copy each worker's frames before releasing it. Identical paths can point to different disks. |

To copy from a worker-mounted share:

```sh
mkdir -p ./renders/shot
rsync -a render-a:/shared/renders/shot/ ./renders/shot/
```

## Render one scene on a RunPod GPU

On Linux x86_64 workers without `blender` on `PATH` (such as fresh RunPod pods), the `blender` profile downloads SHA256-verified Blender across official mirrors (`5.3.1` on NVIDIA driver `>= 580` or non-NVIDIA hosts, `5.2.6` on older `< 580` drivers; override with `BLENDER_VERSION`), verifies CUDA `cuInit(0)` to refuse silent CPU fallback, and auto-enables Cycles GPU rendering (`OPTIX` on NVIDIA, `HIP` on AMD; override with `BLENDER_CYCLES_DEVICE=OPTIX|CUDA|HIP|CPU|NONE`). Use `--runpod-opt=min-vcpu=14` for CPU-heavy scene preparation before each frame.

```sh
sortie gpus --workload blender --available --limit 5
sortie run --backend=runpod --gpu=auto --runpod-cloud=secure \
  --runpod-opt=workload=blender --runpod-opt=min-vcpu=14 \
  --upload ./shot.blend:/tmp/shot.blend --download /tmp/frames:./frames --rm \
  blender /tmp/shot.blend /tmp/frames 1 8
```

## Render one scene with managed transfers

For a self-contained scene, choose fresh worker paths and a new local destination. This example stages a file, runs Blender, then downloads the output directory; keep the launcher running.

```sh
sortie run --backend=ssh --host=render-a --name preview \
  --upload ./shot.blend:/tmp/preview.blend --download /tmp/preview-frames:./preview-frames \
  blender /tmp/preview.blend /tmp/preview-frames 1 8
```

Verify the 8 local PNGs before `sortie rm preview`; staged `/tmp` paths survive removal on this SSH host and must be cleaned up separately. For [batches](../fleet/README.md#batches), assign distinct frame ranges explicitly (identical replicas render identical frames).

## Render an existing scene on shared storage

Each worker needs `tmux` and the same Blender version on login `PATH`, with the scene, external assets, and output share mounted at identical absolute paths. Use a separate writable output dir per job to avoid clobbering earlier frames.

```sh
for host in render-a render-b; do
  ssh "$host" 'blender --version && command -v tmux && test -r /shared/shot.blend' || exit 1
done

sortie run --backend=ssh --host=render-a -d blender /shared/shot.blend /shared/renders/shot 1 50
sortie run --backend=ssh --host=render-b -d blender /shared/shot.blend /shared/renders/shot 51 100
```

Arguments after `blender`: absolute scene path, absolute output dir, first frame, last frame (inclusive integers 1–1048574; repeat the number for one frame).

Use `sortie logs ID` and `sortie wait ID` per printed session, then check for missing/empty frames on a machine with the share mounted:

```sh
for frame in $(seq 1 100); do
  path=$(printf '/shared/renders/shot/frame-%06d.png' "$frame")
  [ -s "$path" ] || printf 'Missing or empty: %s\n' "$path"
done
```

After the original worker stops, rerun any missing range. Once the output is verified, run `sortie rm ID` for each session; frames on the share survive session cleanup.

## End-to-end example: render eight frames

Run all three blocks in one Bash shell. Replace `render-a` and `render-b` with two distinct SSH hosts configured for key authentication with verified host keys.

| Machine | Requirements |
| --- | --- |
| Launcher | Sortie, Blender, Bash, jq, SSH, rsync, writable `/tmp` |
| Each worker | Matching Blender version, tmux, rsync, writable `/tmp` |

### Create and stage the scene

```bash
set -euo pipefail
hosts=(render-a render-b)
job=$(mktemp -d /tmp/sortie-blender.XXXXXXXX)
mkdir "$job/frames"
printf 'Local job directory: %s\n' "$job"

blender --background --factory-startup --python-exit-code 1 --python-expr "
import bpy
from math import radians
scene = bpy.context.scene
scene.render.engine = 'CYCLES'
scene.cycles.samples = 4
scene.render.resolution_x = 320
scene.render.resolution_y = 180
scene.render.resolution_percentage = 100
cube = bpy.data.objects['Cube']
cube.keyframe_insert(data_path='rotation_euler', frame=1)
cube.rotation_euler.z = radians(90)
cube.keyframe_insert(data_path='rotation_euler', frame=8)
bpy.ops.wm.save_as_mainfile(filepath='$job/cube.blend')
"

for host in "${hosts[@]}"; do
  ssh "$host" "mkdir -m 700 '$job' && mkdir '$job/frames'"
  rsync -a "$job/cube.blend" "$host:$job/"
done
```

### Render and collect the frames

The launcher saves each session ID, waits for both frame ranges, then checks the eight local PNGs.

```bash
ids=()
for i in 0 1; do
  first=$((4 * i + 1))
  last=$((first + 3))
  id=$(sortie -o json run --backend=ssh --host="${hosts[i]}" \
    -d blender "$job/cube.blend" "$job/frames" "$first" "$last" |
    jq -er '.id')
  ids+=("$id")
  printf '%s: frames %s–%s, session %s\n' "${hosts[i]}" "$first" "$last" "$id"
done

for i in 0 1; do
  sortie wait "${ids[i]}"
  rsync -a "${hosts[i]}:$job/frames/" "$job/frames/"
done

for frame in {1..8}; do
  printf -v path '%s/frames/frame-%06d.png' "$job" "$frame"
  [[ -s "$path" ]] || { printf 'Missing or empty: %s\n' "$path" >&2; exit 1; }
done
printf 'Eight rendered frames are in %s/frames\n' "$job"
```

If a job fails, inspect `sortie logs ID`. After verifying the local files, remove the sessions and the staging directories created above. The local scene and frames stay in `$job`.

```bash
for i in 0 1; do
  sortie rm "${ids[i]}"
  ssh "${hosts[i]}" "rm -r -- '$job'"
done
```
