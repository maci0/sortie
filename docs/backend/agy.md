# Antigravity remote agent (experimental)

> **Experimental (off by default).** Strict quotas (e.g. 15-env cap -> `RESOURCE_EXHAUSTED` while old conversations stay open); remote agent declines tailcat SSH setup (unusable for general workloads). Launches, `doctor`, Compose `up`/`scale`/`reconcile`/`rolling-update` refuse `--backend=agy` unless `SORTIE_EXPERIMENTAL_AGY=1` (or `true`). Saved sessions remain inspectable/removable (`ls`, `inspect`, `rm`, `compose down`) without it.

![Sortie starts the agy TUI in tmux and requests a VM; the remote agent must set up tailcat for SSH.](../assets/diagrams/backend-agy.svg)

```sh
SORTIE_EXPERIMENTAL_AGY=1 sortie doctor --backend=agy --profile=shell
SORTIE_EXPERIMENTAL_AGY=1 sortie run --backend=agy shell
```

Prereqs: signed-in `agy`, local tmux. Runs remote-agent TUI in detached session on default local tmux server (even from another server), asking agent to start tailcat + report addr ([rendezvous](../rendezvous/README.md)). Records `TMUX_TMPDIR` (default `/tmp`) for cron/service `ls`/`rm` (older Sortie refuses records). `--rendezvous=gitref` checks private GitHub origin pre-provision (VM push unverified); `tailnet` needs Grok runtime secret. SSH setup must finish pre-profile.

Refusals: `/resume`. `rm` closes local CLI; remote ends at release marker or orphan timeout (end held manually: `/resume` + F4). [Trials](../labs/antigravity-kubernetes.md). Preflight checks local prereqs only; inspect refusal pre-retry. Saved: `sortie inspect ID`, [recovery](../recovery.md).
