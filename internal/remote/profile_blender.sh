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

detect_nvidia_driver_major() {
  drv_major=''
  local drv=''
  if command -v nvidia-smi >/dev/null 2>&1; then
    drv=$(nvidia-smi --query-gpu=driver_version --format=csv,noheader 2>/dev/null | head -n 1 | cut -d. -f1 || true)
  fi
  if [[ $drv =~ ^[0-9]+$ ]]; then
    drv_major=$drv
  fi
}

check_cuda_init() {
  if ! command -v python3 >/dev/null 2>&1; then
    return 0
  fi
  local out rc=0
  out=$(python3 -c "import ctypes, sys
try:
    lib = ctypes.CDLL('libcuda.so.1')
except OSError as e:
    print(f'missing libcuda.so.1: {e}')
    sys.exit(2)
rc = lib.cuInit(0)
if rc != 0:
    print(f'cuInit(0) returned {rc}')
    sys.exit(1)" 2>&1) || rc=$?
  if ((rc != 0)); then
    echo "blender profile: NVIDIA GPU present but CUDA initialization failed (${out}); refusing silent CPU fallback (set BLENDER_CYCLES_DEVICE=CPU to override)" >&2
    exit 1
  fi
}

download_from_mirrors() {
  local series=$1 tarball=$2 dest=$3
  local mirrors=(
    "https://download.blender.org/release/Blender${series}/${tarball}"
    "https://mirrors.ocf.berkeley.edu/blender/release/Blender${series}/${tarball}"
    "https://ftp.nluug.nl/pub/graphics/blender/release/Blender${series}/${tarball}"
    "https://mirror.clarkson.edu/blender/release/Blender${series}/${tarball}"
  )
  downloaded=0
  local url
  for url in "${mirrors[@]}"; do
    rm -f -- "$dest"
    if curl -fsSL --connect-timeout 15 --speed-limit 1000000 --speed-time 10 "$url" -o "$dest" 2>&2; then
      downloaded=1
      return 0
    fi
  done
}

install_blender() {
  local ver53='5.3.1'
  local sha53='32949925325bb85ee4273ea4c05841aa7abad81c5549c1543409f6824bc182fe'
  local ver52='5.2.6'
  local sha52='cb46b4a3f2cb033e4a1813d024ca5b184bd8738194e5aca8e6d313cd8a4cde4e'
  local default_ver=$ver53
  local drv_major=''
  detect_nvidia_driver_major
  # Blender 5.3+ requires NVIDIA driver >= 580 for Cycles GPU; use 5.2.6 on 570 and older drivers.
  if [[ -n $drv_major ]] && ((drv_major < 580)); then
    default_ver=$ver52
  fi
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
  local sha=''
  case "$ver" in
    "$ver53") sha=$sha53 ;;
    "$ver52") sha=$sha52 ;;
    *)
      local sha_list
      sha_list=$(curl -fsSL --retry 3 "https://download.blender.org/release/Blender${series}/blender-${ver}.sha256")
      sha=$(awk -v f="$tarball" '$2 == f {print $1; exit}' <<<"$sha_list")
      if [[ ! $sha =~ ^[0-9a-f]{64}$ ]]; then
        echo "blender profile: could not verify SHA256 for $tarball" >&2
        exit 1
      fi
      ;;
  esac
  local downloaded=0
  download_from_mirrors "$series" "$tarball" "$tmp/$tarball"
  if ((downloaded == 0)); then
    echo "blender profile: failed to download $tarball from all mirrors" >&2
    exit 1
  fi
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
      check_cuda_init
      cycles_device=OPTIX
    elif command -v rocm-smi >/dev/null 2>&1 && rocm-smi --showid >/dev/null 2>&1; then
      cycles_device=HIP
    else
      cycles_device=""
    fi
    ;;
  OPTIX|CUDA)
    if command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi -L >/dev/null 2>&1; then
      check_cuda_init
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
