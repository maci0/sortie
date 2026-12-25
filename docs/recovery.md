# Recovery

Sortie stores session metadata locally. Managed Nomad also persists scheduler state. Recover remote work and its local records separately.

## First steps

1. Run `sortie ps` and `sortie inspect ID` before relaunching. Use `sortie history --since 24h` for recorded events.
2. Save reachable workload logs with `sortie recover ID`. Read it with `sortie logs --saved ID` using the name or ID, or only the numeric ID after removal.
3. A cloud launch that stopped before the VM's address arrived cannot be resumed. If its session is still listed, run `sortie rm --force ID`, then launch again. If `rm` refuses, see [interrupted provisioning](sessions/journal.md#interrupted-provisioning). `sortie recover --scan` skips agents that have a session. It lists, without changing them, Grok agents that Sortie had named and whose session record is gone.
4. Use `sortie pull ID` for Gauntlet or `sortie artifacts pull ID ./recovered` for a script that wrote `artifacts/`. Use a new destination. Check collected files before `sortie rm --dry-run ID`.
5. If a [managed Nomad server](profiles/nomad.md) stopped, restore the same state directory and private address, then run `sortie nomad start`. Check existing jobs before submitting again. A [Paseo](profiles/paseo.md) restart resolves the latest release and reuses its session home. Preserve required history before removing the session.

## State and durability

| State | Where | Durability |
|---|---|---|
| Session records (agent id, tailcat/SSH address, deploy-key id) | `$XDG_STATE_HOME/sortie/*.json` | Written via temp + `fsync` + rename/link + directory `fsync` (`internal/session`); a power loss cannot ack a session then lose it. Writers in several processes take turns on a lock the kernel releases when its holder dies |
| Managed Nomad | `nomad/data/`, `nomad/server.log` inside the state directory | Scheduler data survives idle shutdown; the log is replaced at each server start. Session JSON alone cannot reconstruct jobs, so protect and back up scheduler state separately |
| Event history | `events/` | Observations made by local commands. Missing events cannot prove a workload never ran |
| Compose downloads | `ID.collected` and local output paths | Preserve the manifest path and collected files. Re-run `compose wait` on reachable sessions if collection failed. Check nested files before `down` |
| Paseo daemon home | `~/.sortie/ID/paseo-home/` on the worker with default working directory | Session-local history survives script restart; the version cache outside the session does not hold it |
| Saved run logs | `logs/ID.log` beside them | `rm` salvages to a temp in `logs/`, fsyncs it and renames it over `ID.log` with a directory `fsync` before wiping the machine; creating `logs/` also fsyncs each newly created ancestor, so the first-ever `rm` cannot roll back to no `logs/` after the wipe; a failed or empty transfer never truncates a previously saved log. Of a log over 256 MiB, `rm` and `recover` save the last 256 MiB and say so: copy the whole log with `sortie cp` before `rm` if you need it |
| Last readings of `sortie libvirt` | `libvirt/machines.json` | Disposable: system, hardware, disk use and network addresses of each machine, read again after a loss. The next `sortie libvirt` removes the entries of removed sessions |
| Dropped-work evidence | `logs/ID.dropped` | Fsynced list of shas `rm --force` destroyed, including an unreachable-machine forget (ssh and cloud alike, and a cloud agent whose address never arrived) and a failed work check, both recorded as `unreachable:`/`unchecked:` lines naming no shas; survives the session file |
| Release binary cache | user cache dir | Disposable: downloaded to a temp, fsynced, checksum-verified, renamed with a directory `fsync` whose failure surfaces (`textbound.SyncDir`, `internal/github/github.go` Client.FetchRelease), re-verified by hash on every fetch, re-downloaded on demand |
| List of tailcat relays | `relays.json` in the user cache dir | Disposable: fetched again from `tailcat.dev` after a day, after a loss, and after a failed connection if it is older than an hour |
| Remote checkout + unpushed commits | `~/.sortie/ID/` on the machine | Not backed up. Copy out with `pull` before `rm` (the bundle temp is fsynced before the local fetch, and the fetched pack/objects and ref files after it, so a power loss cannot ack the pull then lose the only copy). `pull` leaves out work inside submodules and nested repositories and the content of Git LFS files: push or copy it from the machine. Plain `rm` refuses to wipe work found nowhere else, `rm --force` records it in `ID.dropped` then wipes |
| Script profile run (`run.log`, `exit-code`, uploaded `env` file) | `~/.sortie/ID/` on the machine | Not backed up. `rm` stops the run (SIGTERM to the PID in `profile.pid` while that process is still the profile, then the tmux session and any `--image` container; `rm --force` goes on if the stop fails), saves `run.log` to `logs/ID.log` like a gauntlet log, then wipes the directory, `env` file included; no checkout, so no unpushed-work check. Whatever the profile wrote elsewhere on the machine (a cluster join, `/var/lib` data) is the profile's to clean up |
| Pulled work (after `pull`) | local repo objects + `refs/remotes/sortie-ID/*` (branch heads, `wip` for the uncommitted snapshot, `detached` for commits on no branch, `stash/N`, `worktree/NAME` for a linked worktree with uncommitted or detached work, and `ref/NAME` for a tag or another ref outside branches made since the launch; each gains a `sortie-` prefix if a branch uses that name) | Each `pull` mirrors the machine: a ref the machine no longer has is deleted from that namespace too. This is the salvage copy `rm`'s work check relies on: once `pull` returns, the objects and refs are fsynced in the local repo's own store (git fetch itself syncs nothing) and survive loss of the machine and of the session file. They ride the repo backup like other local history, but the ref is the only name for machine-only commits: back up the whole repo including `.git`. Losing `.git` loses them: `ID.dropped` still names their shas, but a restored repo without `.git` history cannot be salvaged from them |
| Microagent config | local original (named by `MICROAGENT_CONFIG`) + `~/.sortie/ID/microagent.toml` on the machine | Uploaded per session; the local file is the backup and re-uploads on a fresh launch |
| Deploy key (per-session ed25519 private key) | `~/.sortie/ID/deploy_key` on the machine only | **No local copy exists.** Generated in memory at launch, uploaded over SSH, never written to local disk. Losing the machine (or the `rm` wipe) destroys the only copy, which is acceptable because the key is disposable: a fresh launch mints a new pair and GitHub registration (`rm`/rollback delete the old registration by id/title; without a GitHub token, `rm` and `prune` cannot search by title and print the key title and repo to check by hand) |
| agy CLI log (refusal/failure evidence for `agy` sessions) | `$XDG_CACHE_HOME/sortie/agy/ID.log` (user cache dir; `~/.cache/...` fallback) | Disposable cache, not in the state dir: lost with the cache dir (Status degrades to Unknown for a still-live tmux session, never Running) and removed by a successful `agy` Release. A failed Release keeps it: it is the only record of why the agent refused/failed |
| Cloud-prompt tailcat state (`tc.private.json`, `tc.log`, `posted` marker, `tc.pid`) | `/tmp/sortie-tailcat-XXXXXX/` on the cloud VM, reached through the `/tmp/sortie-tailcat-<topic>.current` symlink a later run reuses | Ephemeral by design: the fixed-region key (synced right after `genkey`, so a VM crash cannot roll it back to absent and mint a fresh address under the recorded one) keeps the tailcat address stable across server restarts on that VM only. It does not survive VM recycling, and no backup restores a live cloud VM from it (see Laptop loss) |
| agy trust entries | `~/.gemini/antigravity-cli/settings.json` | Written by sortie (fsynced temp+rename) but owned by agy; re-created on the next launch if lost. Not sortie state to back up |

For sessions that ran a workload, `rm` saves the run log and any dropped-work record locally before clearing the remote session directory. Without `--force`, a failed inspection, stop or log save aborts before the wipe.

![Removal checks SSH and the session directory, stops the run and saves its log, then checks Gauntlet work. Force can record unreachable, unchecked or dropped work locally. After inspection or the required record, rm wipes any reachable session directory, releases the machine, then deletes the Gauntlet deploy key and local session file.](assets/diagrams/removal.svg)

RPO/RTO (sortie has no backup job of its own to schedule):

- **RPO, local state:** zero for acked session records: every save is
  fsynced (data plus directory; a first save that creates the store dir
  also fsyncs each newly created ancestor) before the operation it
  enables proceeds. Two crash-only windows remain (the running process
  sees the durable state throughout): a crash between requesting
  a machine from an external provider and recording the handle it
  returns, after which `rm` refuses the session until you check the
  backend and run
  `sortie journal --no-resource ID` (see [recover interrupted operations](sessions/journal.md#unidentified-resources));
  and the evidence ordering in `rm --force`: a crash after `Release`
  (machine released, deploy key deleted) but before the session file
  is removed leaves a record pointing at a gone machine; re-run `rm` on
  it, or delete the file by hand.
  A Grok agent whose session file is gone (deleted, a lost laptop) can
  still hold its VM: `sortie doctor --backend=grok` lists it and
  `sortie rm --force AGENT` releases it and deletes its conversation. An agent whose launch was
  interrupted still has Grok's own title, so doctor cannot tell it from
  the account's other agents; its prompt releases the VM once no machine
  has connected for 20 minutes.
- **RPO, remote-only work:** everything `gauntlet` has not pushed,
  until `pull` or a push copies it off the machine: the whole run. No
  point-in-time recovery of it (GitHub history is the PITR for pushed
  branches).
- **RTO:** manual. A lost laptop re-provisions a fresh machine and
  re-runs; a corrupt session file is fixed or deleted by hand (below);
  a bad release is undone by renaming `.prev` back, or a fresh download
  of the prior tag if `.prev` fails to run (below).

Disasters:

- **Laptop/local disk loss.** RPO is everything not yet `pull`ed or
  pushed: remote-only commits die with the session records that could
  reach them. Back up the state dir with your normal home backup;
  nothing restores a live cloud VM from it (the tailcat address is
  useful only while the agent holds its turn open). Restore is a plain
  copy back to `$XDG_STATE_HOME/sortie/`, but a copy that widens modes
  (e.g. `cp`/`tar` without `-p`, a backup tool defaulting to 0644)
  restores files `Load` refuses as corrupt ("permissions … are wider
  than 0600" is the ownership guard, not damage): before first use,
  `chmod 700` the state and `logs/` dirs and `chmod 600` `*.json` and
  `logs/*`, owned by you. A symlinked or foreign-owned restored file
  stays refused; copy it as a regular file owned by you. A restored
  session records the old machine's absolute repo path (`Dir`); when
  that path is gone, id-less commands from the re-cloned repo at its
  new path still reach it because `Resolve` falls back to the newest
  session for the same GitHub repo (`TestResolveRestoredMovedRepo`),
  never across repos, and only while no session's recorded path still
  exists. Then verify: `sortie ls` must list the restored sessions with
  no corrupt warnings (a named file is still refused; re-check its
  mode/owner or fix/delete it per Corrupt session file below), and each
  `logs/ID.log` you expect is present. The restore proves only the
  local files: sessions whose machines are gone need `rm` (or a manual
  forget), not attach.
- **Corrupt session file.** `Load` rejects it (unknown fields, id
  mismatch, trailing data). `List` skips corrupt files and names them
  in its error instead of blocking every session: `ls` warns and lists
  the survivors and `Resolve` by repo still reaches a good session.
  `prune` handles the survivors, keeps the named file and exits 1.
  `rm --all` fails closed on the named error (a sweep claiming
  "every session" must not silently leave one behind), and so does a
  command without an ID outside a repo (the good session is not known
  to be the only one). When every file
  is corrupt, `Resolve` also fails closed on the named error instead of
  claiming the store is empty. Explicit-id commands naming the corrupt
  file still fail in `Load`. Fix or delete the named `*.json` file by
  hand, then retry; that machine is then unreachable by id, so release
  it in the provider dashboard and delete its deploy key
  (`gh api repos/OWNER/REPO/keys`) yourself.
- **Rollback of the binary must not strand state.** Session JSON is
  additive (new keys added with `omitempty`, existing keys never
  renamed/removed), so a *newer* binary loads files an older release
  wrote. Not the reverse: `Load` disallows unknown fields, so an older
  binary rejects as corrupt a file a newer release wrote with a new
  key, or with a new value such as the default cloud rendezvous
  `tailcat`. Downgrading after a bad release therefore fails closed on any
  session that release touched, until those files are deleted by hand
  (above) or the fixed release replaces them. Finish or `rm` every
  live session you still need on the current version *before* the
  downgrade. After renaming `.prev` back, the older binary names each
  rejected file as corrupt and `ls` still lists the survivors; a
  rejected session is unreachable by id (release it in the provider
  dashboard and delete its deploy key yourself, per Corrupt session
  file). Deleting the JSON alone never touches the machine.
- **Bad deploy / rollback.** Only the session JSON contract above governs compatibility. There is no schema migration. Each `update` keeps one prior binary beside the executable as `<binary>.prev` and prints its path. It fsyncs the link’s directory before installing the new binary. A failed link aborts with the old binary intact, so a crash cannot leave the new release with a missing or stale `.prev`.
  Finish or `rm` live sessions on the current version before renaming `.prev` back, or the older binary rejects incompatible records as corrupt. Run the restored binary’s `ls` and `version` and confirm your sessions still list. If `.prev` cannot run, download the prior tag.
- **Malicious or accidental deletion.** `rm --force` bypasses the unpushed-work refusal without prompting and records dropped SHAs before destruction. Treat `--force --all` like `rm -rf` on every session’s remote checkout. The same GitHub token can delete both data (deploy keys) and protection (the key itself). Only saved logs and `ID.dropped` survive use of that credential.
- **Bad-deploy data loss (logical corruption).** If a release corrupts a session file or you delete the state directory, restore a previous home-backup generation, the only point-in-time recovery. Locally, `.prev` retains one binary for rollback. Saved `logs/ID.log` and `ID.dropped` survive session deletion but disappear with the state directory. `Load` rejects unknown fields, mismatched IDs and widened mode or ownership. `List` names corrupt files. A truncated or half-written file cannot pass as a valid session.

Sortie leaves state-directory backups to the operator’s existing home backup. `TestRestoreCopiedStore` (`internal/session`) lists and loads sessions and logs from a byte-for-byte copy mounted at another path and verifies durable saves there. The RTO above remains an estimate pending a lost-laptop drill with real backup tooling and disk loss.
