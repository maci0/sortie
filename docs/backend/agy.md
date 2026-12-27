# Antigravity remote agent (experimental)

> **Experimental (disabled by default).** Antigravity enforces strict agent-environment quotas (such as a 15-environment cap returning `RESOURCE_EXHAUSTED` while old conversations stay open) and its remote agent declines tailcat SSH setup, making the backend largely unusable for general workloads. New launches, `doctor`, and Compose `up`/`scale`/`reconcile`/`rolling-update` refuse `--backend=agy` unless `SORTIE_EXPERIMENTAL_AGY=1` (or `true`) is set. Existing saved `agy` sessions remain inspectable and removable (`ls`, `inspect`, `rm`, `compose down`) without the flag.

![Sortie starts the agy TUI in tmux and requests a VM. The remote agent must set up tailcat for SSH.](../assets/diagrams/backend-agy.svg)

```sh
SORTIE_EXPERIMENTAL_AGY=1 sortie doctor --backend=agy --profile=shell
SORTIE_EXPERIMENTAL_AGY=1 sortie run --backend=agy shell
```

Sign in to Antigravity and install `agy` and tmux locally. Sortie drives the remote-agent TUI in a detached session on your default local tmux server (even when launched from another server) and asks the agent to start tailcat and report its address ([rendezvous](../rendezvous/README.md)). The session records that server's `TMUX_TMPDIR` (default `/tmp`) so `ls`/`rm` find it from cron/services (older Sortie refuses these records). `--rendezvous=gitref` checks private GitHub origin before provisioning (VM push access unverified); `tailnet` requires a Grok runtime secret. SSH setup must finish before profiles run.

Read refusals with `/resume`; `rm` closes the local CLI while the remote agent ends at the release marker or orphan timeout (end held conversations manually via `/resume` + F4). [Trial results and terminal access](../labs/antigravity-kubernetes.md)

Preflight checks local prerequisites only; if the agent declines setup, inspect the conversation before retrying. For saved sessions, use `sortie inspect ID` and [recovery](../recovery.md).
