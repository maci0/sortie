#!/usr/bin/env bash
set -euo pipefail
umask 077
port=${PASEO_PORT:-6767}
if [[ ! $port =~ ^[1-9][0-9]{0,4}$ ]] || (( port > 65535 || $# )); then
  echo "paseo profile: no arguments expected; set PASEO_PORT to 1-65535" >&2
  exit 2
fi
platform=$(uname -sm)
if [[ $platform != "Linux x86_64" ]]; then
  echo "paseo profile: requires Linux x86_64" >&2
  exit 1
fi
releases=https://github.com/maci0/paseo-bun/releases
fetch=(curl -q -fsS --proto '=https' --proto-redir '=https' --retry 2)
latest=$("${fetch[@]}" -I -m 30 -o /dev/null -w '%{redirect_url}' "$releases/latest")
version=${latest#"$releases/tag/bun-aot-v"}
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+-bun\.[0-9]+$ ]]; then
  echo "paseo profile: unexpected latest release tag" >&2
  exit 1
fi
archive=paseo-bun-$version-linux-x64-aot.tar.gz
url=$releases/download/bun-aot-v$version/$archive
checksum=$("${fetch[@]}" -L -m 30 --max-filesize 4096 "$url.sha256")
read -r sha file <<<"$checksum"
if [[ ! $sha =~ ^[0-9a-f]{64}$ || $file != "$archive" ]]; then
  echo "paseo profile: invalid release checksum file" >&2
  exit 1
fi
echo "paseo profile: maci0/paseo-bun $version"
base=$HOME/.sortie/paseo-bun
dir=$base/$version-$sha
if [[ ! -x $dir/paseo-bun ]]; then
  mkdir -p "$base"
  tmp=$(mktemp -d "$base/.install-XXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  "${fetch[@]}" -L --connect-timeout 30 --speed-limit 1024 --speed-time 60 -o "$tmp/dist.tar.gz" "$url"
  echo "$sha  $tmp/dist.tar.gz" | sha256sum -c -
  tar -xzf "$tmp/dist.tar.gz" -C "$tmp"
  mv -T "$tmp/paseo-bun" "$dir" 2>/dev/null || [[ -x $dir/paseo-bun ]]
  rm -rf "$tmp"
  trap - EXIT
fi
export PASEO_LISTEN="127.0.0.1:$port" PASEO_RELAY_ENABLED=false
exec "$dir/paseo-bun" daemon run --home "$PWD/paseo-home"
