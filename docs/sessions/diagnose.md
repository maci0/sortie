# Local support bundles

`sortie diagnose [ID]` (ID/name; default: repo latest, else sole saved outside repo). Local store only (no network); writes user-private (if FS supports ACL/perms) JSON bundle in temp dir, prints abs path (`-o json`: `path`).

- **In:** format version, platform, Sortie release version (if known), backend, profile, transport, rendezvous (empty for `ssh`/`provider`), keep setting, saved-state flags for address/agent handle.
- **Out:** IDs, names, addresses, handles, repos/paths, labels, args, env, creds, logs. Review pre-share; delete after.
