#!/bin/sh
# sortie-git-safe: run your own interactive git with sortie's hardened -c
# prefix, so a crafted .git/config in an untrusted checkout cannot execute
# code while you inspect it (core.fsmonitor off, pager cat, hooks /dev/null,
# sshCommand batch-mode ssh, credential helper cleared, protocol.allow=user,
# diff.external cleared, attributes file /dev/null, git's own signature
# programs), plus pins for every
# filter/textconv/merge driver the repo config names (clean/smudge/textconv
# to cat, process/external-command/merge drivers emptied). Same policy as
# internal/gitrepo applies to the tool's own git calls.
# Usage: sortie-git-safe <git args...>
set -eu
real_git=$(command -v git) || { echo "sortie-git-safe: git not found on PATH" >&2; exit 127; }

# Platform null device and temp root: on Windows /dev/null is relative (a
# crafted repo could plant a dev/null hooks dir) and /tmp does not exist.
# Mirrors internal/gitrepo's os.DevNull pin. POSIX usually leaves TEMP/TMP
# unset, so TMPDIR or /tmp wins there.
case "$(uname -s 2>/dev/null || echo unknown)" in
  MINGW*|MSYS*|CYGWIN*) devnull=NUL ;;
  *) devnull=/dev/null ;;
esac
tmp_root=${TMPDIR:-${TEMP:-${TMP:-/tmp}}}

# Strip caller GIT_CONFIG_* env config (as internal/gitrepo's sanitizedGitEnv does):
# an env-defined driver would escape the listing below, and a caller
# GIT_CONFIG_COUNT would collide with the pins.
env_list=$(env)
while IFS= read -r line; do
  v=${line%%=*}
  case $v in
    GIT_CONFIG_COUNT|GIT_CONFIG_PARAMETERS|GIT_CONFIG_KEY_*|GIT_CONFIG_VALUE_*) unset "$v" ;;
    *) ;;
  esac
done <<EOF
$env_list
EOF

# Options before the subcommand (-C, --git-dir, -c ...) select the repo, so the listing runs with
# them. n counts them, including a value given as the next argument. Anything after the
# subcommand is its own (diff -C is copy detection).
n=0
skip=""
for a in "$@"; do
  if [ -n "$skip" ]; then
    skip=""
    n=$((n + 1))
    continue
  fi
  case $a in
    -C|-c|--git-dir|--work-tree|--namespace|--config-env|--super-prefix) skip=1 ;;
    -*) ;;
    *) break ;;
  esac
  n=$((n + 1))
done

# git config --list over the first n arguments; the rotation keeps "$@" quoting in array-less
# POSIX sh. A failed listing fails the wrapper: git without the pins would run the repo's drivers.
listing=$(
  total=$#
  j=0
  while [ "$j" -lt "$total" ]; do
    a=$1
    shift
    if [ "$j" -lt "$n" ]; then set -- "$@" "$a"; fi
    j=$((j + 1))
  done
  exec "$real_git" "$@" -c core.fsmonitor=false -c core.pager=cat -c "core.hooksPath=$devnull" -c 'core.sshCommand=ssh -oBatchMode=yes' -c credential.helper= -c protocol.allow=user -c diff.external= -c "core.attributesFile=$devnull" config --list --show-scope
) || { echo "sortie-git-safe: cannot list the repo's config drivers; refusing to run git unpinned" >&2; exit 1; }

# Pin every driver the repo's own config names (local and worktree scope), mirroring
# gitrepo.driverOverrides. Plain (non-z) listing: a value embedding a newline can forge a line,
# which only adds a spurious pin, never enables a command. Names that are not a bare token are
# skipped; git cannot address them by name. Pins ride the GIT_CONFIG_COUNT env tier
# (command-tier precedence, above repo config), so the caller's argv stays verbatim.
#
# A driver name may contain "=" (filter.a=b.clean): splitting at the first "=" would truncate
# the key and let that driver run. So try every "=" split and pin the first key ending in a
# known driver suffix (a wrong split at worst adds a spurious pin). The pins file is
# tab-separated for the same reason.
tab=$(printf '\t')
# mktemp (0600, O_EXCL): the pins file feeds git's env config, and a predictable name invites a
# symlink pre-plant that truncates a victim file and feeds attacker lines in.
pins_file=$(mktemp "$tmp_root/sortie-git-safe.XXXXXX") || exit 99
trap 'rm -f "$pins_file"' EXIT HUP INT TERM
while IFS= read -r line; do
  case $line in
    local"$tab"* | worktree"$tab"*) ;;
    *) continue ;;
  esac
  rest_kv=${line#*"$tab"}
  prefix=""
  while [ -n "$rest_kv" ]; do
    case $rest_kv in
      *=*) ;;
      *) break ;;
    esac
    key=$prefix${rest_kv%%=*}
    after=${rest_kv#*=}
    r=${key#*.}
    name=${r%.*}
    case $name in
      "" | *[!A-Za-z0-9._=-]*) ;;
      *)
        case $key in
          filter.*.clean | filter.*.smudge | diff.*.textconv)
            printf '%s\tcat\n' "$key"
            break
            ;;
          filter.*.process | diff.*.command | merge.*.driver)
            printf '%s\t\n' "$key"
            break
            ;;
          *) ;;
        esac
        ;;
    esac
    prefix="$key="
    rest_kv=$after
  done
done > "$pins_file" <<EOF
$listing
EOF
sort -u -o "$pins_file" "$pins_file"
i=0
while IFS="$tab" read -r k v; do
  [ -n "$k" ] || continue
  # Variable names are a fixed prefix and a counter; k and v are values, never parsed as shell.
  export "GIT_CONFIG_KEY_$i=$k" "GIT_CONFIG_VALUE_$i=$v"
  i=$((i + 1))
done < "$pins_file"
rm -f "$pins_file"
trap - EXIT HUP INT TERM
if [ "$i" -gt 0 ]; then
  GIT_CONFIG_COUNT=$i
  export GIT_CONFIG_COUNT
fi

# -c cannot unset diff.external (an empty value is run as a command), so diff/log/show/whatchanged
# get --no-ext-diff right after the subcommand; any other command reaching it fails.
sub=""
j=0
for a in "$@"; do
  if [ "$j" -eq "$n" ]; then
    sub=$a
    break
  fi
  j=$((j + 1))
done
case $sub in
  diff | log | show | whatchanged)
    total=$#
    j=0
    while [ "$j" -lt "$total" ]; do
      a=$1
      shift
      set -- "$@" "$a"
      [ "$j" -eq "$n" ] && set -- "$@" --no-ext-diff
      j=$((j + 1))
    done
    ;;
  *) ;;
esac
# GIT_PAGER also beats pager.<command>, which core.pager does not. The gpg programs are git's own
# defaults: a format with %G? or log.showSignature runs whatever the repo names.
export GIT_PAGER=cat
exec "$real_git" -c gpg.program=gpg -c gpg.openpgp.program=gpg -c gpg.x509.program=gpgsm -c gpg.ssh.program=ssh-keygen -c core.fsmonitor=false -c core.pager=cat -c "core.hooksPath=$devnull" -c 'core.sshCommand=ssh -oBatchMode=yes' -c credential.helper= -c protocol.allow=user -c diff.external= -c "core.attributesFile=$devnull" "$@"
