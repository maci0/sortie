#!/usr/bin/env bash
# Runs on the machine at launch, after the vars file, scripts, binaries and keys are in
# ~/.sortie/<id> (safe to re-run after an ambiguous failure). Prepares the checkout and starts
# run.sh in tmux session sortie-<id>.
set -euo pipefail
# shellcheck source=/dev/null # vars is rendered per session by sortie
. "$(dirname "$0")/vars"

# A rerun (launch retry after an ambiguous failure) must converge, not start gauntlet twice
# (duplicate commits, pushes, review passes): a live tmux session or a finished run's exit-code
# means this session already launched. The guard precedes the tool probes so missing tools (or
# a PATH the retry shell stripped) cannot fail a converged no-op. Without tmux on PATH only
# exit-code decides; a live run then falls through and fails loudly on the missing tool.
if [ -e "$D/exit-code" ] || { command -v tmux >/dev/null && tmux has-session -t "=sortie-$ID" 2>/dev/null; }; then
  exit 0
fi

for t in git tmux curl; do
  command -v "$t" >/dev/null || { echo "missing on this machine: $t" >&2; exit 1; }
done
# SHA-256 capability, not name: GNU sha256sum on Linux, BSD `shasum -a 256` on stock macOS.
if command -v sha256sum >/dev/null; then
  sha256() { sha256sum "$@"; }
elif command -v shasum >/dev/null; then
  sha256() { shasum -a 256 "$@"; }
else
  echo "missing on this machine: sha256sum (or shasum)" >&2; exit 1
fi

# Only Linux x86_64 (gauntlet/microagent are linux_amd64; grok's /workspace is x86_64): an
# arm64 ssh server must fail before any clone/fetch/configure side effects.
host_platform=$(uname -sm)
case "$host_platform" in
  "Linux x86_64") ;;
  *) echo "this machine is $host_platform; only Linux x86_64 is supported (gauntlet/microagent are linux_amd64)" >&2; exit 1 ;;
esac

# WORKDIR may be rm -rf'd below, so accept only what the launcher provisions: Grok's
# /workspace or this session's ~/.sortie/<id>/<repo>. "/", "~" or a broad path must never
# reach the rm; a ".." component would climb out of the session dir.
workdir_safe=""
case "$WORKDIR" in
  */.. | */../*) ;;
  /workspace | "$HOME"/.sortie/"$ID"/*) workdir_safe=1 ;;
  *) ;;
esac
if [ -z "$workdir_safe" ]; then
  echo "refusing unsafe WORKDIR: $WORKDIR" >&2
  exit 1
fi
# A repository named like one of the session's own files would replace it with the checkout.
case "${WORKDIR#"$D"/}" in
  bin | vars | env | setup.sh | run.sh | toolchains.sh | known_hosts | deploy_key | microagent.toml | run.log | running | exit-code)
    echo "cannot check out a repository named ${WORKDIR##*/}: sortie uses that name in the session directory" >&2
    exit 1
    ;;
  *) ;;
esac

# The deploy key is used through core.sshCommand under host alias sortie-github: a cloud VM's gitconfig
# rewrites github.com URLs to a short-lived token, and the alias matches none of those rewrites.
GIT_SSH="ssh -i $D/deploy_key -o IdentitiesOnly=yes -o UserKnownHostsFile=$D/known_hosts -o HostKeyAlias=github.com -o HostName=github.com -o User=git"
if [ ! -d "$WORKDIR/.git" ]; then
  # Clone into a per-process temp, then publish: two racing setup.sh runs
  # cloning straight to $WORKDIR make the loser fail ("destination path
  # already exists") and its rollback wipes the winner's checkout. The temp
  # is in $D (same filesystem as $WORKDIR on every backend); the trap
  # removes it on failure.
  clone_tmp=$(mktemp -d "$D/clone-XXXXXX")
  trap 'rm -rf "$clone_tmp"' EXIT
  if [ -n "$HAVE_KEY" ]; then
    git -c core.sshCommand="$GIT_SSH" clone -q --branch "$BRANCH" "git@sortie-github:$REPO.git" "$clone_tmp/repo"
  else
    git clone -q --branch "$BRANCH" "https://github.com/$REPO.git" "$clone_tmp/repo"
  fi
  # Publish only if still absent: a racer that won keeps its checkout (same
  # repo/branch) and ours is discarded. mkdir claims $WORKDIR atomically
  # (one racer wins); the clone's top-level entries move in .git first, so
  # a racing reader converges on the winner as soon as it lands. mv -T
  # treats the destination as a file, never a directory to move into: a
  # racer that broke a stale claim and published first would otherwise see
  # our tree nested at $WORKDIR/.git/.git and $WORKDIR/<dir>/<dir> (junk
  # its run could commit). The marker inside .git is ours alone, so a
  # replacement checkout stops our entry moves instead of mixing trees.
  # The loser polls ~1s for the winner's .git; only a still-absent .git
  # (debris from a clone killed halfway) is cleared for one claim retry.
  if [ ! -d "$WORKDIR/.git" ]; then
    mkdir -p "$(dirname "$WORKDIR")"
    publish_clone() {
      local marker="sortie-publish-$$"
      : > "$clone_tmp/repo/.git/$marker"
      mv -T "$clone_tmp/repo/.git" "$WORKDIR/.git" 2>/dev/null || return 0
      [ -e "$WORKDIR/.git/$marker" ] || return 0
      for entry in "$clone_tmp"/repo/* "$clone_tmp"/repo/.[!.]* "$clone_tmp"/repo/..?*; do
        # -L: a link moved before its target, or a broken one, fails -e.
        [ -e "$entry" ] || [ -L "$entry" ] || continue
        [ -e "$WORKDIR/.git/$marker" ] || return 0
        dest="$WORKDIR/$(basename "$entry")"
        mv -T "$entry" "$dest" 2>/dev/null || [ -e "$dest" ] || [ -L "$dest" ]
      done
      rm -f "$WORKDIR/.git/$marker"
    }
    if mkdir "$WORKDIR" 2>/dev/null; then
      publish_clone
    elif [ ! -d "$WORKDIR/.git" ]; then
      for _ in 1 2 3 4 5 6 7 8 9 10; do
        [ -d "$WORKDIR/.git" ] && break
        sleep 0.1
      done
      if [ ! -d "$WORKDIR/.git" ]; then
        rm -rf "$WORKDIR"
        if mkdir "$WORKDIR" 2>/dev/null; then
          publish_clone
        fi
      fi
    fi
    unset -f publish_clone
  fi
  rm -rf "$clone_tmp"
  trap - EXIT
fi
cd "$WORKDIR"
re=${REPO//./\\.}
remote_url=$(git remote get-url origin)
grep -qE "github\.com[:/]$re(\.git)?/?$|sortie-github:$re\.git$" <<<"$remote_url" ||
  { echo "$WORKDIR is not a clone of $REPO" >&2; exit 1; }
if [ -n "$HAVE_KEY" ]; then
  git remote set-url origin "git@sortie-github:$REPO.git"
  git config core.sshCommand "$GIT_SSH"
fi
git fetch -q origin "refs/heads/$BRANCH"
git checkout -q "$BRANCH"
# Grok's own checkout comes from an environment Build and can be behind the branch.
git merge -q --ff-only FETCH_HEAD
git config user.name "$GN"
git config user.email "$GE"
# Cloud VMs sign commits with the provider's key (global commit.gpgsign), shown by GitHub as
# Unverified under the user's name, so the run's commits go out unsigned.
git config commit.gpgsign false
git config tag.gpgsign false

# Zig projects: install the version build.zig.zon asks for, checksum-verified, shared across sessions.
# A commented-out minimum_zig_version (older zig init templates) asks for nothing.
zig_v=$(sed -n '/^[[:space:]]*\/\//d; s/.*minimum_zig_version *= *"\([^"]*\)".*/\1/p' build.zig.zon 2>/dev/null || true)
# zig_v is repo-controlled and becomes a path under ~/.sortie/zig/, a symlink target and
# curl/jq input: accept only a plain version token (no "..", leading dot, shell/URL metachars).
case $zig_v in
  "") ;;
  *[!0-9A-Za-z._+-]* | .* | *..*) echo "build.zig.zon: bad minimum_zig_version: $zig_v" >&2; exit 1 ;;
  *) ;;
esac
if [ -n "$zig_v" ]; then
  z=$HOME/.sortie/zig/$zig_v
  if [ ! -x "$z/zig" ]; then
    command -v jq >/dev/null || { echo "build.zig.zon wants Zig $zig_v; installing it needs jq" >&2; exit 1; }
    # No redirects off ziglang.org: the index supplies the tarball URL and
    # shasum, so an attacker host would defeat the checks below.
    idx=$(curl -fsS --proto '=https' --tlsv1.2 -m 60 https://ziglang.org/download/index.json)
    # The pin is a minimum, and ziglang.org deletes development builds (0.17.0-dev.657+2faf8debf): take the
    # lowest release of its line that meets it or, before there is one, the current build of that version.
    zig_got=$(jq -r --arg v "${zig_v%%-dev.*}" '
      def n: split(".") | map(tonumber);
      def release: test("^[0-9]+([.][0-9]+){2}$");
      if $v | release | not then "" else
        ([keys[] | select(release) | select(n[:2] == ($v | n[:2]) and n >= ($v | n))] | min_by(n)) //
        (.master.version // "" | select(startswith($v + "-dev.") and test("^[0-9.]+-dev[.][0-9]+[+][0-9a-f]+$"))) // ""
      end' <<<"$idx")
    [ -n "$zig_got" ] || { echo "ziglang.org has no Zig $zig_v" >&2; exit 1; }
    z=$HOME/.sortie/zig/$zig_got
    case $zig_got in *-dev.*) zig_index_key=master ;; *) zig_index_key=$zig_got ;; esac
  fi
  if [ ! -x "$z/zig" ]; then
    # Map uname onto the index key, failing loudly on an unknown arch/OS. The
    # platform gate above leaves only x86_64-linux; this keeps a loosened gate
    # from fetching a wrong tarball.
    host_arch=$(uname -m)
    case $host_arch in
      x86_64|amd64) zig_arch=x86_64 ;;
      *) echo "unsupported machine architecture: $host_arch" >&2; exit 1 ;;
    esac
    zig_os=$(uname -s)
    case $zig_os in
      Linux) zig_os=linux ;;
      *) echo "unsupported machine OS: $zig_os" >&2; exit 1 ;;
    esac
    zig_key="$zig_arch-$zig_os"
    url=$(jq -r --arg v "$zig_index_key" --arg k "$zig_key" '.[$v][$k].tarball' <<<"$idx")
    sha=$(jq -r --arg v "$zig_index_key" --arg k "$zig_key" '.[$v][$k].shasum' <<<"$idx")
    if [ "$url" = null ] || [ "$url" = "" ]; then echo "ziglang.org has no Zig $zig_v for $zig_key" >&2; exit 1; fi
    # Require an https://ziglang.org/ URL and a 64-hex digest, so a poisoned
    # entry cannot point curl at another host (or pass a leading-dash URL as a
    # flag) or feed sha256sum -c a line whose file side escapes $zig_tar.
    case $url in
      https://ziglang.org/*) ;;
      *) echo "ziglang.org sent a non-ziglang.org tarball URL for $zig_v: $url" >&2; exit 1 ;;
    esac
    case $sha in
      ????????????????????????????????????????????????????????????????) ;;
      *) echo "ziglang.org sent a malformed shasum for $zig_v" >&2; exit 1 ;;
    esac
    case $sha in
      *[!0-9a-f]*) echo "ziglang.org sent a non-hex shasum for $zig_v" >&2; exit 1 ;;
      *) ;;
    esac
    # Per-process temps: a racing rerun shares $D and ~/.sortie/zig, and
    # fixed names would let one run's rm -rf delete the other's tree
    # mid-install. They are removed below or by the trap on failure.
    mkdir -p "$HOME/.sortie/zig"
    # No .tar.xz suffix: the download is un-xz'd once below, and the file mktemp creates is
    # the one removed.
    zig_tar=$(mktemp "$D/zig-XXXXXX")
    zig_tmpdir=$(mktemp -d "$HOME/.sortie/zig/.install-XXXXXX")
    zig_raw=""
    trap 'rm -rf "$zig_tmpdir" "$zig_tar" ${zig_raw:+"$zig_raw"}' EXIT
    curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 30 --speed-limit 1024 --speed-time 60 -o "$zig_tar" "$url"
    # sha256sum and shasum share the "<hash>  <file>" format. No --quiet: BSD shasum -c
    # rejects unknown options.
    echo "$sha  $zig_tar" | sha256 -c -
    # One xz pass serves both listing gates and the extraction: -J on each would un-xz
    # the whole tree three times. The spool sits beside $zig_tmpdir, on the filesystem
    # that holds the install. xz is optional: absent from PATH or failing, tar -J reads
    # the tarball on each pass instead of failing an install that used to work.
    zig_src=$zig_tar
    zig_j=J
    if command -v xz >/dev/null; then
      zig_raw=$(mktemp "$HOME/.sortie/zig/.raw-XXXXXX")
      if xz -dc "$zig_tar" >"$zig_raw"; then
        zig_src=$zig_raw
        zig_j=""
      else
        rm -f "$zig_raw"
        zig_raw=""
        echo "xz -dc failed; unpacking the Zig tarball with tar -J on each pass" >&2
      fi
    fi
    # Listing gate before extraction: a poisoned index entry naming another
    # ziglang.org object passes the checksum yet could carry absolute/parent
    # members or a link whose target escapes $zig_tmpdir (tar without GNU's
    # guard writes later members through it). Refuse those; internal
    # relative links stay allowed. Links need the verbose listing (tar -t
    # shows them as plain paths). --strip-components=1 maps pkg/a/b to a/b,
    # so a target resolves against pkg/a and anything reaching pkg/.. escapes.
    bad_entry=""
    zig_listing=$(tar -t"$zig_j"f "$zig_src")
    while IFS= read -r entry; do
      case $entry in
        /*|../*|*/../*|*/..) bad_entry=$entry; break ;;
        *) ;;
      esac
    done <<EOF
$zig_listing
EOF
    if [ -n "$bad_entry" ]; then
      echo "ziglang.org tarball for $zig_v lists unsafe entry: $bad_entry" >&2
      exit 1
    fi
    while IFS= read -r ventry; do
      case $ventry in
        l*|h*) ;;
        *) continue ;;
      esac
      link_target=$(printf '%s' "$ventry" | sed -n 's/.* -> //p')
      case $link_target in
        /*) bad_entry=$ventry; break ;;
        *) ;;
      esac
      # Strip " -> target" first: it is the last field of a verbose line.
      link_name=$(printf '%s' "$ventry" | sed 's/ -> .*//' | awk '{print $NF}')
      # More ".." than the member's depth below pkg/ escapes $zig_tmpdir.
      depth=$(printf '%s' "$link_name" | awk -F/ '{print NF-2}')
      ups=$(printf '%s' "$link_target" | tr '/' '\n' | grep -c '^\.\.$' || true)
      if [ "$ups" -gt "$depth" ]; then bad_entry=$ventry; break; fi
    done <<EOF
$(tar -tv"$zig_j"f "$zig_src" || true)
EOF
    if [ -n "$bad_entry" ]; then
      echo "ziglang.org tarball for $zig_v lists escaping link: $bad_entry" >&2
      exit 1
    fi
    tar -x"$zig_j"f "$zig_src" -C "$zig_tmpdir" --strip-components=1 --no-same-owner --no-same-permissions
    rm -f "$zig_raw"
    # Publish only if still absent; a losing racer keeps the winner's
    # (identical, verified) install. mv -T refuses to nest inside it.
    if [ ! -x "$z/zig" ]; then
      mv -T "$zig_tmpdir" "$z" 2>/dev/null || [ -x "$z/zig" ] || { echo "failed to install Zig $zig_v into $z" >&2; exit 1; }
    fi
    rm -rf "$zig_tmpdir" "$zig_tar" ${zig_raw:+"$zig_raw"}
    trap - EXIT
  fi
  ln -sf "$z/zig" "$D/bin/zig"
  mkdir -p "$HOME/.cache/zig"
fi

(umask 077; : >> "$D/run.log")

# A racing rerun may have started the session since the guard; tmux then
# refuses the duplicate name, and that session counts as success (run.sh's
# one-shot guard is the second defence).
if ! err=$(tmux new-session -d -s "sortie-$ID" -x 200 -y 50 "$D/run.sh" 2>&1); then
  tmux has-session -t "=sortie-$ID" 2>/dev/null || { echo "tmux could not start the session: $err" >&2; exit 1; }
fi
