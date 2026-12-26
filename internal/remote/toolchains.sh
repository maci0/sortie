#!/usr/bin/env bash
# Install the current repo's pinned toolchains without a model.
# Runs as the Grok environment's install command (Builds snapshot the result, so later VMs boot
# with it) and from run.sh on a cloud VM before gauntlet (a VM booted from an older Build).
# Idempotent: a matching tool already on PATH is kept. A repository's own .sortie/install.sh replaces the
# detection below. Exits 1 if any install failed; every other tool is still attempted.
set -uo pipefail

if [ -f .sortie/install.sh ]; then
  echo "toolchains: running the repository's .sortie/install.sh"
  exec bash .sortie/install.sh </dev/null
fi

machine=$(uname -sm)
[ "$machine" = "Linux x86_64" ] || { echo "toolchains: only Linux x86_64 is supported" >&2; exit 1; }
bin=$HOME/.local/bin
tools=$HOME/.sortie/tools
mkdir -p "$bin" "$tools"
export PATH="$bin:$HOME/.cargo/bin:$PATH"
failed=()
fetch() { curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 30 --speed-limit 1024 --speed-time 60 "$@"; }
# verify FILE SHA256: a 64-hex digest the caller read from the publisher's own checksum list.
verify() {
  case $2 in *[!0-9a-f]* | "") echo "toolchains: bad checksum for $1" >&2; return 1 ;; *) ;; esac
  [ ${#2} -eq 64 ] && echo "$2  $1" | sha256sum -c --quiet -
}
# pin FILE: the version a pin file names, without what version managers skip: comments, NAME=VALUE settings,
# blank lines and space, a byte order mark, a leading v and a trailing .x.
pin() {
  sed -e $'1s/^\357\273\277//' -e 's/#.*//; s/^[[:space:]]*//; s/[[:space:]]*$//; /^$/d; /^[A-Za-z_]*=/d; s/^v\([0-9]\)/\1/; s/\(\.x\)*$//' "$1" | head -n 1
}
# newest RANGE: of the X.Y.Z releases on stdin, one per line, the newest that meets RANGE as npm or uv writes it:
# 22, 22.x, ^1.2, ~1.2.3, >=20 <23, ~=0.8.0, !=1.2.3, alternatives with ||. Prints nothing if none does or RANGE
# is something else.
newest() {
  awk -v range="$1" '
    # The first n parts of p as one number, the last of them raised by up.
    function num(p, n, up,   i, v) {
      for (i = 1; i <= 3; i++) v = v * 100000 + (i <= n ? p[i] : 0) + (i == n ? up : 0)
      return v + 0
    }
    BEGIN {
      alt = 1; hi[1] = 1e15
      while (match(range, /^[ ,]*(\|\||[<>=~^!]*[ ]*v?[0-9x*][0-9.x*]*)/)) {
        op = ver = substr(range, 1, RLENGTH)
        range = substr(range, RLENGTH + 1)
        if (op ~ /\|/) { lo[++alt] = 0; hi[alt] = 1e15; continue }
        gsub(/[^<>=~^!]/, "", op); gsub(/[^0-9.x*]/, "", ver)
        parts = split(ver, p, ".")
        for (k = 0; k < parts && p[k + 1] ~ /^[0-9]+$/; k++) {}
        if (k > 3) { bad = 1; break }
        if (!k) continue
        from = num(p, k, 0); to = num(p, k, 1)
        if (op == "^") { for (i = 1; i < k && !(p[i] + 0); i++) {} to = num(p, i, 1) }
        else if (op == "~") to = num(p, k < 2 ? k : 2, 1)
        else if (op == "~=") to = num(p, k - 1, 1)
        else if (op == ">=") to = 1e15
        else if (op == ">") { from = to; to = 1e15 }
        else if (op == "<") { to = from; from = 0 }
        else if (op == "<=") from = 0
        else if (op == "!=") { skip[p[1] + 0 "." p[2] + 0 "." p[3] + 0]; continue }
        else if (op !~ /^=?=?$/) { bad = 1; break }
        if (from > lo[alt] + 0) lo[alt] = from
        if (to < hi[alt]) hi[alt] = to
      }
      if (range ~ /[^ ]/) bad = 1
    }
    { sub(/^v/, "") }
    !bad && /^[0-9]+\.[0-9]+\.[0-9]+$/ {
      split($0, p, ".")
      n = num(p, 3, 0)
      if (n > best + 0 && !($0 in skip)) for (i = 1; i <= alt; i++) if (n >= lo[i] + 0 && n < hi[i]) { best = n; v = $0 }
    }
    END { if (v != "") print v }'
}
# step NAME CMD...: run one install, record a failure and go on. A Grok Build pipes this script into bash, so
# an install that reads its input would swallow the rest of it.
step() {
  local name=$1
  shift
  if "$@" </dev/null; then echo "toolchains: $name ok"; else echo "toolchains: $name FAILED" >&2; failed+=("$name"); fi
}

# Go: any go >= 1.21 fetches the go.mod toolchain itself (checksum database), so only a missing go
# is installed, at the version of go.work or else go.mod. "go 1.22" names a language version, no release: the
# newest Go builds it, and "go 1.20.5" too, which Go before 1.21 refuses to read.
install_go() {
  local v tmp sha
  command -v jq >/dev/null || { echo "installing Go needs jq" >&2; return 1; }
  v=$(sed -n 's/^toolchain go\([0-9][0-9.]*\)$/\1/p; s/^go \([0-9]*\.[0-9]*\.[0-9]*\)$/\1/p' go.work go.mod 2>/dev/null | head -n 1)
  case $v in 1.[0-9].* | 1.1[0-9].* | 1.20.*) v='' ;; *) ;; esac
  [ -n "$v" ] || v=$(fetch "https://go.dev/dl/?mode=json" | jq -r '.[0].version | ltrimstr("go")') || return 1
  sha=$(fetch "https://go.dev/dl/?mode=json&include=all" | jq -r --arg f "go$v.linux-amd64.tar.gz" '.[].files[] | select(.filename == $f) | .sha256')
  tmp=$(mktemp -d) || return 1
  fetch -o "$tmp/go.tgz" "https://dl.google.com/go/go$v.linux-amd64.tar.gz" && verify "$tmp/go.tgz" "$sha" &&
    rm -rf "$tools/go" && tar -C "$tools" -xzf "$tmp/go.tgz" &&
    ln -sfn "$tools/go/bin/go" "$bin/go" && ln -sfn "$tools/go/bin/gofmt" "$bin/gofmt"
  local rc=$?
  rm -rf "$tmp"
  return "$rc"
}

# uv from its GitHub release, checked against the release's own .sha256: the newest that meets the repository's
# required-version, without which uv refuses every command there. uv.toml replaces pyproject.toml's [tool.uv].
# If no release meets it, the latest is installed and names the mismatch itself.
install_uv() {
  local tmp sha want current v='' url=https://github.com/astral-sh/uv/releases
  local key='s/^[[:space:]]*required-version[[:space:]]*=[[:space:]]*["'\'']\([^"'\'']*\).*/\1/p'
  if [ -f uv.toml ]; then want=$(sed -n "$key" uv.toml); else want=$(sed -n "/^[[:space:]]*\[tool\.uv\]/,/^[[:space:]]*\[/$key" pyproject.toml 2>/dev/null); fi
  if command -v uv >/dev/null; then
    [ -n "$want" ] || return 0
    current=$(uv --version | cut -d' ' -f2 | newest "$want")
    [ -z "$current" ] || return 0
  fi
  if [ -n "$want" ]; then
    # The tag list Git reads: GitHub's API limits requests per address, which cloud VMs share.
    v=$(fetch "https://github.com/astral-sh/uv.git/info/refs?service=git-upload-pack" |
      sed -n 's|.*refs/tags/\([0-9.]*\)$|\1|p' | newest "$want") || return 1
  fi
  if [ -n "$v" ]; then url=$url/download/$v; else url=$url/latest/download; fi
  url=$url/uv-x86_64-unknown-linux-gnu.tar.gz
  tmp=$(mktemp -d) || return 1
  fetch -o "$tmp/uv.tgz" "$url" && sha=$(fetch "$url.sha256" | cut -d' ' -f1) && verify "$tmp/uv.tgz" "$sha" &&
    tar -C "$tmp" -xzf "$tmp/uv.tgz" && install -m 755 "$tmp"/uv-*/uv "$tmp"/uv-*/uvx "$bin/"
  local rc=$?
  rm -rf "$tmp"
  return "$rc"
}

# bun from its GitHub release, checked against the release's SHASUMS256.txt. A .bun-version can name a range
# (1.2, ^1.2.3): its newest release is installed unless a present bun meets it. latest is no pin.
install_bun() {
  local tmp sha v='' want current='' base=https://github.com/oven-sh/bun/releases
  if [ -f .bun-version ]; then v=$(pin .bun-version); fi
  want=$v
  if command -v bun >/dev/null; then current=$(bun --version); fi
  if [ -z "$v" ] || [ "$v" = latest ]; then
    [ -z "$current" ] || return 0
    base="$base/latest/download"
  elif [ "$v" = canary ]; then
    # Only --revision tells a canary build (1.4.4-canary.1+963452075) from a release.
    if [ -n "$current" ]; then current=$(bun --revision); fi
    case $current in *-canary.*) return 0 ;; *) ;; esac
    base="$base/download/canary"
  else
    current=$(newest "$v" <<<"$current")
    [ -z "$current" ] || return 0
    if ! [[ $v =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
      # The tag list Git reads: GitHub's API limits requests per address, which cloud VMs share.
      v=$(fetch "https://github.com/oven-sh/bun.git/info/refs?service=git-upload-pack" |
        sed -n 's|.*refs/tags/bun-v\([0-9.]*\)$|\1|p' | newest "$v") || return 1
    fi
    [ -n "$v" ] || { echo ".bun-version: want a Bun version (1.2.23, or a range such as 1.2 or ^1.2.3), got: $want" >&2; return 1; }
    base="$base/download/bun-v$v"
  fi
  tmp=$(mktemp -d) || return 1
  fetch -o "$tmp/bun.zip" "$base/bun-linux-x64.zip" &&
    sha=$(fetch "$base/SHASUMS256.txt" | awk '$2 == "bun-linux-x64.zip" {print $1}') && verify "$tmp/bun.zip" "$sha" &&
    unzip -q -o "$tmp/bun.zip" -d "$tmp" && install -m 755 "$tmp/bun-linux-x64/bun" "$bin/bun" && ln -sfn bun "$bin/bunx"
  local rc=$?
  rm -rf "$tmp"
  return "$rc"
}

# Node at the .nvmrc/.node-version pin from nodejs.org, checked against its SHASUMS256.txt. A pin can name a
# range (22, 22.x, >=20 <23), an LTS line (lts/*, lts/jod, jod) or the newest release (node): the newest release
# of it is installed unless a present node meets the range or is that release.
install_node() {
  local v want tmp sha f lts='' current='' kept
  want=$(pin "$1")
  v=$want
  case $v in
    node | latest | current | stable) v='*' ;;
    lts | lts-latest | lts/latest) v='*' lts='*' ;;
    [A-Za-z]*) lts=${v#lts[-/]} v='*' ;;
    *) ;;
  esac
  if command -v node >/dev/null; then current=$(node --version); fi
  if [ "$v" != '*' ]; then
    kept=$(newest "$v" <<<"$current")
    [ -z "$kept" ] || return 0
  fi
  if ! [[ $v =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    command -v jq >/dev/null || { echo "$1: finding a Node release for $want needs jq" >&2; return 1; }
    v=$(fetch https://nodejs.org/dist/index.json | jq -r --arg lts "$lts" '
      .[] | select($lts == "" or (.lts and ($lts == "*" or (.lts | ascii_downcase) == ($lts | ascii_downcase)))) | .version' |
      newest "$v") || return 1
    [ -n "$v" ] || { echo "$1: want a Node version (22.11.0, or a range such as 22 or ^22.11.0) or lts/NAME, got: $want" >&2; return 1; }
    [ "$current" != "v$v" ] || return 0
  fi
  f=node-v$v-linux-x64.tar.xz
  tmp=$(mktemp -d) || return 1
  fetch -o "$tmp/$f" "https://nodejs.org/dist/v$v/$f" &&
    sha=$(fetch "https://nodejs.org/dist/v$v/SHASUMS256.txt" | awk -v f="$f" '$2 == f {print $1}') && verify "$tmp/$f" "$sha" &&
    rm -rf "$tools/node" && mkdir -p "$tools/node" && tar -C "$tools/node" --strip-components=1 -xJf "$tmp/$f" &&
    (for x in node npm npx; do ln -sfn "$tools/node/bin/$x" "$bin/$x" || exit 1; done)
  local rc=$?
  rm -rf "$tmp"
  return "$rc"
}

# rustup from static.rust-lang.org, checked against its published .sha256; it then installs the
# rust-toolchain pin itself. Without a pin (a channel, a path or the old bare channel name; a file can
# list only components) cargo needs a default toolchain.
install_rustup() {
  local tmp sha default=stable url=https://static.rust-lang.org/rustup/dist/x86_64-unknown-linux-gnu/rustup-init
  if grep -qsE '^[[:space:]]*((channel|path)[[:space:]]*=|[a-z0-9][A-Za-z0-9._-]*[[:space:]]*$)' rust-toolchain rust-toolchain.toml; then default=none; fi
  tmp=$(mktemp -d) || return 1
  fetch -o "$tmp/rustup-init" "$url" && sha=$(fetch "$url.sha256" | cut -d' ' -f1) && verify "$tmp/rustup-init" "$sha" &&
    chmod +x "$tmp/rustup-init" && "$tmp/rustup-init" -y --no-modify-path --default-toolchain "$default" -q
  local rc=$?
  rm -rf "$tmp"
  return "$rc"
}

if [ -f go.mod ] || [ -f go.work ]; then
  command -v go >/dev/null || step go install_go
  command -v go >/dev/null && step "go mod download" go mod download
fi
if [ -f uv.lock ] || [ -f pyproject.toml ]; then
  step uv install_uv
  [ -f uv.lock ] && command -v uv >/dev/null && step "uv sync" uv sync --frozen
fi
for pin in .nvmrc .node-version; do
  [ -f "$pin" ] || continue
  step node install_node "$pin"
  break
done
if [ -f .bun-version ] && [ ! -f bun.lock ] && [ ! -f bun.lockb ]; then step bun install_bun; fi
if [ -f bun.lock ] || [ -f bun.lockb ]; then
  bun_deps() { install_bun && bun install --frozen-lockfile; }
  step "bun install" bun_deps
elif [ -f package-lock.json ] && command -v npm >/dev/null; then
  step "npm ci" npm ci
fi
if [ -f Cargo.toml ] || [ -f rust-toolchain ] || [ -f rust-toolchain.toml ]; then
  command -v rustup >/dev/null || step rustup install_rustup
  if command -v cargo >/dev/null; then
    # With its crates in subdirectories a root has nothing to fetch, and any cargo call installs its pin.
    if [ -f Cargo.toml ]; then step "cargo fetch" cargo fetch; else step "rust toolchain" cargo --version; fi
  fi
fi
shfiles=$(git ls-files "*.sh" 2>/dev/null) || shfiles=""
if [ -n "$shfiles" ] && ! command -v shellcheck >/dev/null; then
  root=()
  if ((EUID != 0)); then root=(sudo -n); fi
  # apt waits only for dpkg's lock, and only if told to. A machine that is updating itself holds the others too.
  apt_get() {
    local end=$((SECONDS + 300)) log rc
    log=$(mktemp)
    while :; do
      rc=0
      # A file, not a pipe: a service the packages start could hold a pipe open.
      "${root[@]}" env DEBIAN_FRONTEND=noninteractive LC_ALL=C apt-get -o DPkg::Lock::Timeout=60 "$@" </dev/null 2>"$log" || rc=$?
      if [ "$rc" -eq 0 ] || [ "$SECONDS" -ge "$end" ] || [[ $(<"$log") != *"Could not get lock"* ]]; then break; fi
      echo "waiting for another apt to finish" >&2
      sleep 5
    done
    [ ! -s "$log" ] || printf '%s\n' "$(<"$log")" >&2
    rm -f "$log"
    return "$rc"
  }
  # A fresh VM image ships no apt package lists, so the first install needs an update.
  install_shellcheck() {
    apt_get install -y -q shellcheck || { apt_get update -q && apt_get install -y -q shellcheck; }
  }
  step shellcheck install_shellcheck
fi

# Login shells (run.sh loads ~/.profile) see what landed in ~/.local/bin and ~/.cargo/bin.
mark='# sortie toolchains'
# shellcheck disable=SC2016 # $HOME and $PATH expand when ~/.profile runs, not now
grep -qxF "$mark" "$HOME/.profile" 2>/dev/null ||
  printf '\n%s\nexport PATH="$HOME/.local/bin:$HOME/.cargo/bin:$PATH"\n' "$mark" >> "$HOME/.profile"

if [ ${#failed[@]} -gt 0 ]; then
  echo "toolchains: failed: ${failed[*]}" >&2
  exit 1
fi
