#!/usr/bin/env bash
set -euo pipefail

if (($# == 0)); then
  echo "usage: sortie run [OPTIONS] buildkit BUILDCTL_BUILD_FLAGS..." >&2
  exit 2
fi
if [[ "$PWD" == *:* ]]; then
  echo "buildkit profile: workspace path cannot contain a colon" >&2
  exit 2
fi

root=()
docker_local=(env -u DOCKER_CONTEXT docker --host unix:///var/run/docker.sock)
if ! "${docker_local[@]}" info >/dev/null 2>&1; then
  root=(sudo -n)
  docker_local=("${root[@]}" "${docker_local[@]}")
  if ! "${docker_local[@]}" info >/dev/null 2>&1; then
    echo "buildkit profile: start Docker on the worker and grant access to its local socket" >&2
    exit 1
  fi
fi

# Stopping the client leaves the container building: its first process ignores the signals Docker forwards.
# A stop (rm's TERM, tmux's HUP, Ctrl-C) kills the container by name.
session=${0%/*}
name=sortie-buildkit-${session##*/}-$$
stop() {
  stopped=$1
  [[ -z $pid ]] && return 0
  "${root[@]}" kill "$pid" 2>/dev/null || :
  "${docker_local[@]}" kill "$name" >/dev/null 2>&1 || :
  wait || : # a second signal makes it fail, which would end the script here with that status
  exit "$1"
}
stopped='' pid=''
trap 'stop 130' INT
trap 'stop 143' HUP TERM
"${docker_local[@]}" run --rm --name "$name" --privileged \
  --volume "$PWD:/workspace" --workdir /workspace \
  --entrypoint buildctl-daemonless.sh moby/buildkit:buildx-stable-1 build "$@" &
pid=$!
[[ -z $stopped ]] || stop "$stopped"
wait "$pid"
