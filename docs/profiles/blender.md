# Distributed Blender rendering with Sortie

Disjoint frame ranges/worker; uses scene's render engine; background mode, embedded Python auto-exec disabled. First run: [eight-frame example](#end-to-end-example-render-eight-frames) (2 SSH workers, no shared FS).

## Where the frames go

![Sortie launches render-a and render-b over SSH; both read shared scene assets, render disjoint PNG ranges, and write to a shared mount read by the launcher.](../assets/diagrams/profiles-blender.svg)

Numbered PNGs. SSH carries commands/logs only; use shared storage, `sortie cp`, managed transfers, or `rsync`.

|Location|Collect|
|-|-|
|Launcher export|Direct on launcher disk|
|Launcher+worker share|Launcher mount|
|Workers-only share|Copy sequence from either worker post-finish|
|Worker-local|Copy each pre-release (same path ≠ same disk)|

From worker share:

```sh
mkdir -p ./renders/shot
rsync -a render-a:/shared/renders/shot/ ./renders/shot/
```

## Render one scene on a RunPod GPU

Linux x86_64 w/o `blender` on `PATH` (e.g. RunPod): fetches SHA256-verified Blender from official mirrors (`5.3.1` NVIDIA driver `>=580`/non-NVIDIA; `5.2.6` `<580`; `BLENDER_VERSION` overrides), checks CUDA `cuInit(0)` (refuses silent CPU fallback), enables Cycles GPU (`OPTIX` NVIDIA, `HIP` AMD; `BLENDER_CYCLES_DEVICE=OPTIX|CUDA|HIP|CPU|NONE`). `--runpod-opt=min-vcpu=14` for CPU-heavy prep.

```sh
sortie gpus --workload blender --available --limit 5
sortie run --backend=runpod --gpu=auto --runpod-cloud=secure \
  --runpod-opt=workload=blender --runpod-opt=min-vcpu=14 \
  --upload ./shot.blend:/tmp/shot.blend --download /tmp/frames:./frames --rm \
  blender /tmp/shot.blend /tmp/frames 1 8
```

## Render one scene with managed transfers

Self-contained scene: fresh worker paths + new local dest; keep launcher running:

```sh
sortie run --backend=ssh --host=render-a --name preview \
  --upload ./shot.blend:/tmp/preview.blend --download /tmp/preview-frames:./preview-frames \
  blender /tmp/preview.blend /tmp/preview-frames 1 8
```

Verify 8 PNGs before `sortie rm preview`; `/tmp` survives SSH removal (clean separately). [Batches](../fleet/README.md#batches): set distinct ranges (replicas duplicate frames).

## Render an existing scene on shared storage

Req: `tmux` + matching Blender on login `PATH`; identical abs paths for scene/assets/share; separate writable output dir/job.

```sh
for host in render-a render-b; do
  ssh "$host" 'blender --version && command -v tmux && test -r /shared/shot.blend' || exit 1
done

sortie run --backend=ssh --host=render-a -d blender /shared/shot.blend /shared/renders/shot 1 50
sortie run --backend=ssh --host=render-b -d blender /shared/shot.blend /shared/renders/shot 51 100
```

Args: `<abs-scene> <abs-out> <first> <last>` (inclusive ints `1–1048574`; repeat for 1 frame). `sortie logs ID`, `sortie wait ID`; check missing/empty:

```sh
for frame in $(seq 1 100); do
  path=$(printf '/shared/renders/shot/frame-%06d.png' "$frame")
  [ -s "$path" ] || printf 'Missing or empty: %s\n' "$path"
done
```

Rerun missing ranges after original worker stops; `sortie rm ID` post-verify (share persists).

## End-to-end example: render eight frames

One Bash shell for all 3 blocks; replace `render-a`/`render-b` with 2 SSH hosts (key auth, verified host keys).

Launcher: Sortie, Blender, Bash, `jq`, SSH, `rsync`, writable `/tmp`. Workers: matching Blender, `tmux`, `rsync`, writable `/tmp`.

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

Saves IDs, waits, checks 8 PNGs:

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

Failure: `sortie logs ID`. Post-verify cleanup (`$job` stays local):

```bash
for i in 0 1; do
  sortie rm "${ids[i]}"
  ssh "${hosts[i]}" "rm -r -- '$job'"
done
```
