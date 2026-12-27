#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 4 ]]; then
  echo 'usage: blender profile -- SCENE.blend OUTPUT_DIR FIRST_FRAME LAST_FRAME' >&2
  exit 2
fi
scene=$1
output=$2
first=$3
last=$4
if [[ $scene != /* || ! -f $scene || ! -r $scene || $output != /* ]]; then
  echo 'blender profile: supply a readable scene and an absolute output directory on the worker' >&2
  exit 2
fi
if [[ ! $first =~ ^[1-9][0-9]{0,6}$ || ! $last =~ ^[1-9][0-9]{0,6}$ ]] ||
   ((first > last || last > 1048574)); then
  echo 'blender profile: frames must satisfy 1 <= FIRST_FRAME <= LAST_FRAME <= 1048574' >&2
  exit 2
fi

install_blender() {
  local default_ver='5.3.1'
  local default_sha='32949925325bb85ee4273ea4c05841aa7abad81c5549c1543409f6824bc182fe'
  local ver=${BLENDER_VERSION:-$default_ver}
  if [[ ! $ver =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "blender profile: invalid BLENDER_VERSION: $ver" >&2
    exit 2
  fi
  local series=${ver%.*}
  local dir="$HOME/.local/blender-${ver}"
  if [[ -x "$dir/blender" ]]; then
    blender_bin="$dir/blender"
    return 0
  fi
  local os_name arch
  os_name=$(uname -s)
  arch=$(uname -m)
  if [[ $os_name != Linux || $arch != x86_64 ]]; then
    echo 'blender profile: blender is not on PATH (auto-install supports Linux x86_64 only)' >&2
    exit 1
  fi
  if command -v apt-get >/dev/null 2>&1; then
    local apt=(apt-get) uid
    uid=$(id -u)
    if [[ $uid -ne 0 ]] && command -v sudo >/dev/null 2>&1; then
      apt=(sudo -n apt-get)
    fi
    DEBIAN_FRONTEND=noninteractive "${apt[@]}" update -qq >&2 || true
    DEBIAN_FRONTEND=noninteractive "${apt[@]}" install -y -qq --no-install-recommends \
      ca-certificates curl xz-utils libx11-6 libxxf86vm1 libxfixes3 libxi6 libxkbcommon0 \
      libsm6 libice6 libxrender1 libxrandr2 libxinerama1 libxcursor1 libgl1 libegl1 \
      libgomp1 libfontconfig1 >&2 || true
  fi
  mkdir -p -- "$HOME/.local"
  local tmp
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/sortie-blender.XXXXXX")
  trap 'rm -rf -- "$tmp"' RETURN
  local tarball="blender-${ver}-linux-x64.tar.xz"
  local base="https://download.blender.org/release/Blender${series}"
  local sha=''
  if [[ $ver == "$default_ver" ]]; then
    sha=$default_sha
  else
    local sha_list
    sha_list=$(curl -fsSL --retry 3 "${base}/blender-${ver}.sha256")
    sha=$(awk -v f="$tarball" '$2 == f {print $1; exit}' <<<"$sha_list")
    if [[ ! $sha =~ ^[0-9a-f]{64}$ ]]; then
      echo "blender profile: could not verify SHA256 for $tarball" >&2
      exit 1
    fi
  fi
  curl -fsSL --retry 3 "${base}/${tarball}" -o "$tmp/$tarball"
  printf '%s  %s\n' "$sha" "$tmp/$tarball" | sha256sum -c - >&2
  tar -xJf "$tmp/$tarball" -C "$tmp"
  rm -rf -- "$dir"
  mv -- "$tmp/blender-${ver}-linux-x64" "$dir"
  blender_bin="$dir/blender"
}

blender_bin=$(command -v blender || true)
if [[ -z $blender_bin ]]; then
  install_blender
fi

cycles_device=${BLENDER_CYCLES_DEVICE:-auto}
case "$cycles_device" in
  auto)
    if command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi -L >/dev/null 2>&1; then
      cycles_device=OPTIX
    elif command -v rocm-smi >/dev/null 2>&1 && rocm-smi --showid >/dev/null 2>&1; then
      cycles_device=HIP
    else
      cycles_device=""
    fi
    ;;
  NONE|none)
    cycles_device=""
    ;;
  *)
    ;;
esac

mkdir -p -- "$output"
args=(--background --disable-autoexec "$scene" -o "$output/frame-######" -F PNG -x 1 -f "$first..$last")
if [[ -n $cycles_device ]]; then
  args+=(-- --cycles-device "$cycles_device")
fi
exec "$blender_bin" "${args[@]}"
