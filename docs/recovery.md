# Recovery

Local session metadata + managed Nomad scheduler state; recover remote work & local records separately.

## First steps

1. `sortie ps`, `sortie inspect ID`, `sortie history --since 24h` before relaunch.
2. Save reachable log: `sortie recover ID`; read `sortie logs --saved ID` (name/ID; numeric ID only post-rm).
3. Cloud launch stopped pre-addr: `sortie recover ID` waits/connects (Grok reads [from VM](rendezvous/README.md#what-the-channel-controls); Agy untested, needs `--rendezvous=ntfy`/`gitref`), leaves shell sans profile (launch opts unsaved) → copy files, `sortie rm --force ID`, relaunch. Agents release unreachable VMs after 20m; if `rm` refuses see [interrupted provisioning](sessions/journal.md#interrupted-provisioning). `sortie recover --scan` lists (read-only) untracked Sortie-named Grok agents.
4. Collect outputs: `sortie pull ID` (Gauntlet) or `sortie artifacts pull ID ./recovered` (scripts writing `artifacts/`, new dest) before `sortie rm --dry-run ID`.
5. Stopped [managed Nomad](profiles/nomad.md): restore the same state dir + private addr, `sortie nomad start`, check jobs pre-resubmit. [Paseo](profiles/paseo.md) restarts resolve latest release + reuse session home; save history pre-`rm`.

## State and durability

| State | Path | Durability |
|---|---|---|
| Session records (agent id, tailcat/SSH addr, deploy-key id) | `$XDG_STATE_HOME/sortie/*.json` | Temp+`fsync`+rename/link+dir `fsync` (`internal/session`); power loss can't ack then lose. Multi-process lock (kernel-released on holder death) |
| Managed Nomad | `<state>/nomad/data/`, `nomad/server.log` | Data survives idle shutdown; log replaced each start. Session JSON can't reconstruct jobs; back up separately |
| Event history | `events/` | Local cmd observations; missing ≠ workload never ran |
| Compose downloads | `ID.collected`, local output paths | Keep manifest path + collected files; rerun `compose wait` if failed; check nested files pre-`down` |
| Paseo daemon home | `~/.sortie/ID/paseo-home/` (worker, default workdir) | Session-local history survives script restart; external version cache doesn't hold it |
| Saved run logs | `logs/ID.log` | `rm` salvages temp in `logs/`, fsyncs, renames over `ID.log` + dir `fsync` pre-wipe; creating `logs/` fsyncs new ancestors (first `rm` can't lose `logs/`); failed/empty transfer never truncates prior log. >256 MiB: `rm`/`recover` save last 256 MiB & warn (`sortie cp` full log pre-`rm`) |
| `sortie libvirt` readings | `libvirt/machines.json` | Disposable (system/hw/disk/net, re-read on loss); next `sortie libvirt` prunes removed sessions |
| Dropped-work evidence | `logs/ID.dropped` | Fsynced SHAs destroyed by `rm --force`, + `unreachable:`/`unchecked:` (no SHAs) for unreachable SSH/cloud/no-addr forget or failed work check; survives session file |
| Release binary cache | user cache dir | Disposable: temp+fsync+checksum+rename+dir `fsync` (errors surface: `textbound.SyncDir`, `internal/github/github.go` `Client.FetchRelease`); hash re-verified each fetch; re-downloaded on demand |
| Tailcat relays | `<cache>/relays.json` | Disposable: re-fetched from `tailcat.dev` after 1d, on loss, or post-failed-connect if >1h old |
| Remote checkout + unpushed commits | `~/.sortie/ID/` (machine) | Unbacked. `pull` pre-`rm` (bundle temp fsynced pre-fetch; pack/objects/refs fsynced post-fetch). `pull` omits submodules, nested repos, Git LFS (push/copy manually). Plain `rm` refuses unique work; `rm --force` logs `ID.dropped` then wipes |
| Script profile (`run.log`, `exit-code`, `env`) | `~/.sortie/ID/` (machine) | Unbacked. `rm` stops run (SIGTERM to the PID in `profile.pid` only if that process is still the profile, then tmux + `--image` container; `--force` continues on stop fail), saves `run.log`→`logs/ID.log`, wipes dir incl. `env` (no checkout → no work check). Files outside dir (cluster join, `/var/lib`) are profile's cleanup |
| Pulled work | local repo objects + `refs/remotes/sortie-ID/*` (branches, `wip` (uncommitted snapshot), `detached` (commits on no branch), `stash/N`, `worktree/NAME` (linked worktree with uncommitted/detached work), `ref/NAME` for post-launch tags/refs; `sortie-` prefix on branch collision) | Each `pull` mirrors machine (deletes gone refs). Salvage copy for `rm` work check: objects/refs fsynced post-fetch (`git fetch` doesn't sync), survive machine/session loss. Back up whole repo incl. `.git` (ref is sole name for machine-only commits; losing `.git` loses them despite `ID.dropped` SHAs) |
| Microagent config | `MICROAGENT_CONFIG` + `~/.sortie/ID/microagent.toml` | Uploaded per session; local file is backup, re-uploads on launch |
| Deploy key (ed25519 private) | `~/.sortie/ID/deploy_key` (machine only) | **No local copy** (RAM-generated, SSH-uploaded, never local disk). Disposable: fresh launch mints pair + GitHub reg (`rm`/rollback delete by id/title; sans GitHub token, `rm`/`prune` can't search by title, print title+repo for manual check) |
| `agy` CLI log (refusal/fail evidence) | `$XDG_CACHE_HOME/sortie/agy/ID.log` (`~/.cache/...` fallback) | Disposable cache (not state dir): loss degrades live tmux `Status` to `Unknown` (never `Running`); removed on `agy` Release success, kept on fail (sole refusal/fail record) |
| Cloud-prompt tailcat state (`tc.private.json`, `tc.log`, `posted`, `tc.pid`) | `/tmp/sortie-tailcat-XXXXXX/` via `/tmp/sortie-tailcat-<topic>.current` symlink (reused by a later run) | Ephemeral: fixed-region key synced post-`genkey` (crash can't mint new addr under recorded one) stabilizes addr across restarts on that VM only; lost on VM recycle; no backup revives live cloud VM |
| `agy` trust entries | `~/.gemini/antigravity-cli/settings.json` | Written by sortie (fsynced temp+rename), owned by `agy`; recreated next launch; not sortie backup state |

Workload `rm` saves log + dropped-work locally pre-wipe; sans `--force`, failed inspect/stop/log-save aborts pre-wipe.

![Removal checks SSH/session dir, stops run, saves log, checks Gauntlet work (force records unreachable/unchecked/dropped work), then wipes reachable session dir, releases machine, then deletes deploy key and session file.](assets/diagrams/removal.svg)

RPO/RTO (no built-in backup):

- **RPO local state:** 0 for acked session records (temp+fsync+dir fsync+new ancestors on first save). 2 crash-only windows (live processes see durable state): (1) crash between provider provision & handle save → `rm` refuses until backend checked + `sortie journal --no-resource ID` ([unidentified resources](sessions/journal.md#unidentified-resources)); (2) crash in `rm --force` post-`Release` (machine released, deploy key deleted) pre-unlink → rerun `rm` or delete JSON. Orphaned Grok agents sans session file hold VMs: `sortie doctor --backend=grok` lists, `sortie rm --force AGENT` releases/deletes; interrupted launches keep Grok default title (invisible to doctor), self-release after 20m unconnected.
- **RPO remote-only:** all unpushed/unpulled `gauntlet` work (whole run; no PITR beyond pushed GitHub history).
- **RTO:** manual (re-provision post-laptop-loss; fix/delete corrupt JSON; rename `.prev` back or re-download prior tag on bad release).

Disasters:

- **Laptop/disk loss:** Unpulled/unpushed commits die w/ session records. Back up state dir w/ home backup (can't revive ended cloud VMs). Restore to `$XDG_STATE_HOME/sortie/`; widened modes (`cp`/`tar` sans `-p`, `0644`) fail `Load` ("permissions … are wider than 0600") → `chmod 700` state/`logs/` dirs, `chmod 600` `*.json`/`logs/*`, user-owned regular files (symlinks/foreign owners refused). Moved repo (`Dir`): ID-less cmds from re-clone work via `Resolve` fallback to newest session for same GitHub repo (`TestResolveRestoredMovedRepo`; never cross-repo; only if recorded path missing). Verify `sortie ls` (no corrupt warnings) + `logs/ID.log`; dead-machine sessions need `rm`/forget, not attach.
- **Corrupt session file:** `Load` rejects unknown fields, ID mismatch, trailing data, widened mode/owner (truncation/half-writes fail). `List` skips/names corrupt files: `ls` warns & lists survivors, repo `Resolve` finds good sessions, `prune` processes survivors & exits 1. `rm --all`, out-of-repo ID-less cmds, all-corrupt `Resolve` fail closed; explicit-ID cmds fail in `Load`. Fix/delete named `*.json` & retry; release orphaned machine in provider dashboard + delete deploy key (`gh api repos/OWNER/REPO/keys`) manually.
- **Binary rollback / bad deploy:** Session JSON additive (`omitempty`, no renames/removals/migrations): newer reads older, not vice versa (`Load` rejects unknown keys or new values e.g. rendezvous `tailcat`). Finish/`rm` live sessions *before* downgrade; else older binary marks corrupt (deleting JSON never touches machine → manual release + deploy-key delete). `update` keeps `<binary>.prev` (fsynced dir pre-swap; failed link keeps old binary), prints path. Rename `.prev` back (or download prior tag if `.prev` won't run); verify `ls` + `version`.
- **Malicious/accidental deletion:** `rm --force` skips work checks unprompted, logs dropped SHAs in `ID.dropped` pre-wipe (`--force --all` = `rm -rf` all remote checkouts). Same GitHub token can delete deploy keys; only saved logs + `ID.dropped` survive.
- **Logical corruption / state dir loss:** Restore earlier home-backup generation (sole PITR); `logs/ID.log` & `ID.dropped` survive session deletion but die w/ state dir.

Backups = operator home backup. `TestRestoreCopiedStore` (`internal/session`) verifies list/load/logs/durable saves from byte-copy at another path; RTO stays estimate pending real lost-laptop drill.
