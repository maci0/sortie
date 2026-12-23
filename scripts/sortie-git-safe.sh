#!/bin/sh
# sortie-git-safe: run your own interactive git with sortie's hardened -c prefix, so a crafted .git/config
# in an untrusted checkout cannot execute code, replace or delete your other files, or redirect a login.
# The prefix: core.fsmonitor off, pager cat, hooks /dev/null, sshCommand batch-mode ssh, credential helper
# cleared, no terminal codes in a login prompt, protocol.allow=user without ext:: or autocorrection to it,
# fetch.bundleURI and diff.external cleared, attributes file /dev/null if the repo names one, git's own
# signature programs, and core.unsetenvvars cleared, with which Git for Windows would hide the pins from
# the programs git starts.
# It adds a pin for each key the repo config sets for filter/textconv/merge drivers (except Git LFS's own
# git-lfs filter-process), Git LFS extensions, transfers and storage, config hooks, aliases, core.gitProxy,
# askpass, saved cookies, editors, rebase instruction formats, diff and merge tools, remote helpers and
# patch suffixes given as a path, signing keys, trailers, archive formats, submodule update commands, help
# viewers, browsers, web servers, git svn and mail commands. git before 2.31 ignores these pins, so there
# it refuses a repo that needs one.
# It also refuses a repo that sets remote.<name>.uploadpack or receivepack, gc.recentObjectsHook,
# sendemail.smtpServerOption, include or includeIf, which cannot be pinned; a proxy, http.curloptResolve or
# the server, port or TLS settings of send-email or imap-send, which decide where the user's login goes; or
# core.worktree to a directory outside it.
# internal/gitrepo applies the static prefix and driver pins to the tool's own
# git calls. Submodule configs are not read: status, diff, log and show compare
# only a submodule's commit, and fetch and pull skip submodules. Overriding that
# (--ignore-submodules=none, --submodule=diff, --recurse-submodules) or running
# another command that enters submodules uses their config unpinned.
# Usage: sortie-git-safe <git args...>
set -eu
real_git=$(command -v git) || { echo "sortie-git-safe: git not found on PATH" >&2; exit 127; }

# Platform null device: on Windows /dev/null is relative (a crafted repo could
# plant a dev/null hooks dir). Mirrors internal/gitrepo's os.DevNull pin.
case "$(uname -s 2>/dev/null || echo unknown)" in
  MINGW*|MSYS*|CYGWIN*) devnull=NUL ;;
  *) devnull=/dev/null ;;
esac

# Strip the caller's env config (as internal/gitrepo's sanitizedGitEnv does): an
# env-defined driver would escape the listing below, as would every repo driver
# under GIT_CONFIG, the one file `git config` then reads and other commands do
# not. A caller GIT_CONFIG_COUNT would collide with the pins.
env_list=$(env)
while IFS= read -r line; do
  v=${line%%=*}
  case $v in
    GIT_CONFIG|GIT_CONFIG_COUNT|GIT_CONFIG_PARAMETERS|GIT_CONFIG_KEY_*|GIT_CONFIG_VALUE_*) unset "$v" ;;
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
    -C|-c|--git-dir|--work-tree|--namespace|--config-env|--super-prefix|--attr-source) skip=1 ;;
    -*) ;;
    *) break ;;
  esac
  n=$((n + 1))
done

# repo_config KEY ARGS... prints the value of KEY in the repo the first n ARGS select, with an empty KEY
# every key with its scope, with --local or --worktree the keys and values of that scope, or with
# --show-toplevel or --absolute-git-dir that directory. The rotation keeps "$@" quoting in array-less
# POSIX sh.
repo_config() {
  key=$1
  shift
  total=$#
  j=0
  while [ "$j" -lt "$total" ]; do
    a=$1
    shift
    if [ "$j" -lt "$n" ]; then set -- "$@" "$a"; fi
    j=$((j + 1))
  done
  set -- "$@" -c core.fsmonitor=false -c core.pager=cat -c "core.hooksPath=$devnull" -c core.unsetenvvars= -c 'core.sshCommand=ssh -oBatchMode=yes' -c credential.helper= -c protocol.allow=user -c diff.external= -c "core.attributesFile=$devnull"
  case $key in
    "") set -- "$@" config --list --show-scope --name-only ;;
    --local | --worktree) set -- "$@" config "$key" --list ;;
    --*) set -- "$@" rev-parse "$key" ;;
    *) set -- "$@" config --get "$key" ;;
  esac
  # git without the pins would run the repo's drivers, so a failure here ends the wrapper.
  if ! "$real_git" "$@"; then
    echo "sortie-git-safe: cannot list the repo's config drivers; refusing to run git unpinned" >&2
    exit 1
  fi
}
listing=$(repo_config "" "$@")

# pin sets key k to v. The variable names are a fixed prefix and a counter; k and v are values, never
# parsed as shell.
pin() {
  export "GIT_CONFIG_KEY_$i=$k" "GIT_CONFIG_VALUE_$i=$v"
  i=$((i + 1))
}

# pin_lfs pins k if the user's own Git LFS filter acts on it.
pin_lfs() {
  case $k in
    lfs.extension.*.clean | lfs.extension.*.smudge) v="cat" ;;
    # Git LFS ignores the case of "customtransfer", before 3.8.1 also what surrounds the key, and passes the
    # arguments to a shell unquoted.
    *lfs.[Cc][Uu][Ss][Tt][Oo][Mm][Tt][Rr][Aa][Nn][Ss][Ff][Ee][Rr].*.path*) v="false" ;;
    # It deletes the old files in the tmp of lfs.storage, on status too.
    lfs.*.args | lfs.storage | core.askpass) v="" ;;
    *) return 0 ;;
  esac
  pin
}

# Pin the repo's own keys (local and worktree scope) that name a command, whatever the name in the
# middle: git runs filter "a;b" or hook "a b" like any other. --name-only prints one key per line
# and a key holds no newline, so a value can neither forge nor hide one. Pins ride the
# GIT_CONFIG_COUNT env tier (command-tier precedence, above repo config, no split at "="), so the
# caller's argv stays verbatim.
tab=$(printf '\t')
i=0
scopes=""
attributes=""
while IFS= read -r line; do
  scope=${line%%"$tab"*}
  case $scope in
    local | worktree) ;;
    *) continue ;;
  esac
  case $scopes in
    *"$scope"*) ;;
    *) scopes="$scopes $scope" ;;
  esac
  k=${line#*"$tab"}
  pin_lfs
  case $k in
    filter.*.clean | filter.*.smudge | diff.*.textconv | interactive.difffilter) v="cat" ;;
    filter.*.process)
      # git lfs install --local writes the first two. git prefers them to clean and smudge, and pinned they
      # fail status and checkout: the filter is required.
      v=$(repo_config "$k" "$@")
      case $v in "git-lfs filter-process" | "git-lfs filter-process --skip") continue ;; *) v="" ;; esac
      ;;
    diff.*.command | merge.*.driver) v="" ;;
    core.attributesfile)
      # The user's own stays: it decides, by line endings for one, what status calls changed.
      attributes=repo
      continue
      ;;
    http.*cookiefile | http.*savecookies)
      # git overwrites the cookie file, which may be a shell startup file, with what the server sent.
      k=${k%cookiefile}
      k=${k%savecookies}savecookies
      v="false"
      ;;
    alias.* | difftool.*.path | mergetool.*.path) v="" ;;
    difftool.*.cmd | mergetool.*.cmd) v="false" ;;
    # git evaluates the layout as shell, and a %n in the format starts a rebase instruction such as exec.
    mergetool.*.layout | rebase.instructionformat) v="" ;;
    hook.*.command | core.alternaterefscommand) v="true" ;;
    gpg.ssh.defaultkeycommand | trailer.*.cmd | trailer.*.command) v="true" ;;
    man.*.cmd | man.*.path) v="man" ;;
    browser.*.path) v="" ;;
    remote.*.vcs | diff.tool | diff.guitool | merge.tool | merge.guitool | format.suffix)
      # A path is a program to run or, as a suffix, a file that format-patch overwrites. Anything else is the
      # name of an installed helper or tool, or a plain suffix.
      v=$(repo_config "$k" "$@")
      case $v in */* | *\\*) v="" ;; *) continue ;; esac
      ;;
    browser.*.cmd | guitool.*.cmd | imap.tunnel | instaweb.httpd) v="false" ;;
    # A port is spliced into Perl, the directories hold the server's CGI program and modules, and a
    # Subversion config directory names tunnel commands.
    instaweb.port | instaweb.gitwebdir | instaweb.modulepath | svn.configdir) v="" ;;
    sendemail.*cmd | svn.authorsprog | tar.*.command) v="false" ;;
    submodule.*.update)
      # Only !command runs one. none, merge and rebase protect the submodule's commits from a checkout.
      v=$(repo_config "$k" "$@")
      case $v in "!"*) v="checkout" ;; *) continue ;; esac
      ;;
    core.editor | sequence.editor) v=${VISUAL:-${EDITOR:-vi}} ;;
    core.gitproxy)
      # git uses the first value, so a later pin has no effect. An empty variable disables it.
      export GIT_PROXY_COMMAND="${GIT_PROXY_COMMAND-}"
      continue
      ;;
    remote.*.uploadpack | remote.*.receivepack)
      # Also the first value, with no variable to disable it. A missing object can start a fetch.
      echo "sortie-git-safe: the repo config sets remote.<name>.uploadpack or receivepack, a command git would run; refusing until it is removed from .git/config" >&2
      exit 1
      ;;
    sendemail.smtpserveroption | sendemail.*.smtpserveroption)
      # git passes every value to the mail program, and some options name a command (msmtp --passwordeval).
      echo "sortie-git-safe: the repo config sets sendemail.smtpServerOption, which can name a command for the mail program; refusing until it is removed from .git/config" >&2
      exit 1
      ;;
    gc.recentobjectshook)
      # git runs every value, and fetch, commit and merge can start a collection.
      echo "sortie-git-safe: the repo config sets gc.recentObjectsHook, a command git would run; refusing until it is removed from .git/config" >&2
      exit 1
      ;;
    http.proxy | http.*.proxy | http.curloptresolve | http.*.curloptresolve | remote.*.proxy)
      # git and Git LFS send the user's login for a server to it, on any command that needs a missing object.
      v=$(repo_config "$k" "$@")
      [ -n "$v" ] || continue
      echo "sortie-git-safe: the repo config sets a proxy or http.curloptResolve, an address that would receive your login for the server; refusing until it is removed from .git/config. If it is yours, set it in ~/.gitconfig instead" >&2
      exit 1
      ;;
    sendemail.*smtpserver | sendemail.*smtpserverport | sendemail.*smtpencryption | sendemail.*smtpsslcertpath | imap.host | imap.port | imap.sslverify)
      # send-email and imap-send give this server the user's own login, or send it unencrypted or unchecked.
      echo "sortie-git-safe: the repo config sets a mail server that would receive your login, or how git reaches it (sendemail.smtpServer, smtpServerPort, smtpEncryption or smtpSSLCertPath, imap.host, imap.port or imap.sslVerify); refusing until it is removed from .git/config. If it is yours, set it in ~/.gitconfig instead, for one project as sendemail.<identity>.smtpServer" >&2
      exit 1
      ;;
    core.worktree)
      # A checkout writes there. A submodule names its own directory, whose .git leads back to this repo.
      top=$(repo_config --show-toplevel "$@")
      own=$(repo_config --absolute-git-dir "$@")
      dir=$(unset GIT_DIR; "$real_git" -C "$top" rev-parse --absolute-git-dir 2>/dev/null) || dir=""
      [ "$dir" != "$own" ] || continue
      echo "sortie-git-safe: the repo config sets core.worktree to a directory outside the repo, whose files git would replace; refusing until it is removed from .git/config" >&2
      exit 1
      ;;
    include.path | includeif.*.path)
      # A checkout or merge can fill the file after the listing, and an onbranch condition can start to hold.
      echo "sortie-git-safe: the repo config sets include or includeIf, which can add commands after this check; refusing until it is removed from .git/config" >&2
      exit 1
      ;;
    *) continue ;;
  esac
  pin
done <<EOF
$listing
EOF
# Git LFS before 3.8.1 reads the plain listing by line and splits each line at its first "=", so the
# value or the section name of another key can hold a key of its own. The last line counts, and the pin
# of a name with "=" is such a line too: these pins come after it.
for scope in $scopes; do
  lines=$(repo_config "--$scope" "$@")
  while IFS= read -r line; do
    k=${line%%=*}
    case $k in
      http.proxy | http.*.proxy)
        v=""
        pin
        ;;
      *) pin_lfs ;;
    esac
  done <<EOF
$lines
EOF
done
if [ "$i" -gt 0 ]; then
  version=$("$real_git" version)
  case ${version#git version } in
    2.3[1-9]* | 2.[4-9][0-9]* | 2.[1-9][0-9][0-9]* | [3-9].* | [1-9][0-9]*) ;;
    *)
      echo "sortie-git-safe: the repo config sets a key that has to be turned off, which needs git 2.31 or later; refusing until git is updated or the key (a filter, hook, alias, merge or diff tool, Git LFS setting, ...) is removed from .git/config" >&2
      exit 1
      ;;
  esac
  GIT_CONFIG_COUNT=$i
  export GIT_CONFIG_COUNT
fi

# Config cannot turn these off: an empty diff.external is run as a command, and .gitmodules or
# submodule.<name>.* override diff.ignoreSubmodules and fetch.recurseSubmodules. The options go
# right after the subcommand, so the caller's own win.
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
  diff | log | show | whatchanged) extra="--no-ext-diff --ignore-submodules=dirty" ;;
  status) extra=--ignore-submodules=dirty ;;
  fetch | pull) extra=--no-recurse-submodules ;;
  *) extra="" ;;
esac
if [ -n "$extra" ]; then
  total=$#
  j=0
  while [ "$j" -lt "$total" ]; do
    a=$1
    shift
    set -- "$@" "$a"
    # shellcheck disable=SC2086 # intentional splitting of the fixed option list above
    if [ "$j" -eq "$n" ]; then set -- "$@" $extra; fi
    j=$((j + 1))
  done
fi
# GIT_PAGER also beats pager.<command>, which core.pager does not. The gpg programs are git's own
# defaults: a format with %G? or log.showSignature runs whatever the repo names.
export GIT_PAGER=cat
if [ -n "$attributes" ]; then set -- -c "core.attributesFile=$devnull" "$@"; fi
exec "$real_git" -c gpg.program=gpg -c gpg.openpgp.program=gpg -c gpg.x509.program=gpgsm -c gpg.ssh.program=ssh-keygen -c core.fsmonitor=false -c core.pager=cat -c "core.hooksPath=$devnull" -c core.unsetenvvars= -c 'core.sshCommand=ssh -oBatchMode=yes' -c credential.helper= -c credential.sanitizePrompt=true -c protocol.allow=user -c protocol.ext.allow=never -c fetch.bundleURI= -c help.autoCorrect=0 -c diff.external= -c diff.submodule=short "$@"
